package grpcclient

import (
	"context"
	"google.golang.org/grpc/metadata"
	rp "google.golang.org/grpc/reflection/grpc_reflection_v1alpha"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/types/descriptorpb"
	"io"
	"strings"
)

func (e *Engine) Reflect(ctx context.Context, r ReflectRequest, policy Policy) (DescribeResponse, error) {
	ctx, done, err := e.operation(ctx)
	if err != nil {
		return DescribeResponse{}, err
	}
	defer done()
	p, err := e.reflected(ctx, r.URL, r.Headers, policy.AllowLocal, true)
	if err != nil {
		return DescribeResponse{}, err
	}
	return describePool(p), nil
}
func (e *Engine) reflected(ctx context.Context, url string, headers []KV, local, fresh bool) (*descriptorPool, error) {
	key := reflectKey(url, headers, local)
	if !fresh {
		if p, ok := e.pools.get(key); ok {
			return p, nil
		}
	}
	ctx, cancel := e.reflectionDeadline(ctx, e.reflectTimeout)
	defer cancel()
	p, err := e.reflectInner(ctx, url, headers, local)
	if ctx.Err() == context.DeadlineExceeded {
		return nil, upstream("reflection timed out after 20s")
	}
	if err != nil {
		return nil, err
	}
	e.pools.put(key, p)
	return p, nil
}
func (e *Engine) reflectInner(ctx context.Context, url string, headers []KV, local bool) (*descriptorPool, error) {
	conn, release, err := e.channel(ctx, url, local)
	if err != nil {
		return nil, err
	}
	defer release()
	client := rp.NewServerReflectionClient(conn)
	ctx = metadata.NewOutgoingContext(ctx, outgoing(headers))
	count, total := 0, 0
	account := func(m *rp.ServerReflectionResponse) error {
		count++
		total += proto.Size(m)
		if count > 2048 || total > 8*1024*1024 {
			return upstream("reflection response limit exceeded (2048 messages / 8 MiB)")
		}
		return nil
	}
	listing, err := client.ServerReflectionInfo(ctx)
	if err != nil {
		return nil, upstream("reflection unavailable: " + rpcMessage(err))
	}
	if err = listing.Send(&rp.ServerReflectionRequest{MessageRequest: &rp.ServerReflectionRequest_ListServices{ListServices: "*"}}); err != nil {
		return nil, upstream("reflection unavailable: " + rpcMessage(err))
	}
	listing.CloseSend()
	names := []string{}
	seenNames := map[string]bool{}
	for {
		m, err := listing.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, upstream("reflection listing failed: " + rpcMessage(err))
		}
		if err = account(m); err != nil {
			return nil, err
		}
		if ls := m.GetListServicesResponse(); ls != nil {
			for _, service := range ls.Service {
				name := service.GetName()
				if name == "" || strings.HasPrefix(name, "grpc.reflection") || seenNames[name] {
					continue
				}
				if len(names) >= 1024 {
					return nil, upstream("reflection service limit exceeded (1024 services)")
				}
				seenNames[name] = true
				names = append(names, name)
			}
		}
	}
	if len(names) == 0 {
		return nil, upstream("server returned no services (reflection may be disabled)")
	}
	fetchCtx, fetchCancel := context.WithCancel(ctx)
	defer fetchCancel()
	fetch, err := client.ServerReflectionInfo(fetchCtx)
	if err != nil {
		return nil, upstream("reflection fetch failed: " + rpcMessage(err))
	}
	sendErr := make(chan error, 1)
	senderDone := make(chan struct{})
	defer func() { fetchCancel(); <-senderDone }()
	go func() {
		defer close(senderDone)
		for _, name := range names {
			if err := fetch.Send(&rp.ServerReflectionRequest{MessageRequest: &rp.ServerReflectionRequest_FileContainingSymbol{FileContainingSymbol: name}}); err != nil {
				sendErr <- err
				return
			}
		}
		sendErr <- fetch.CloseSend()
	}()
	set := &descriptorpb.FileDescriptorSet{}
	seen := map[string]bool{}
	for {
		m, err := fetch.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, upstream("reflection descriptors failed: " + rpcMessage(err))
		}
		if err = account(m); err != nil {
			return nil, err
		}
		if fd := m.GetFileDescriptorResponse(); fd != nil {
			for _, data := range fd.FileDescriptorProto {
				file := new(descriptorpb.FileDescriptorProto)
				if proto.Unmarshal(data, file) != nil {
					continue
				}
				name := file.GetName()
				if seen[name] {
					continue
				}
				if len(set.File) >= 4096 {
					return nil, upstream("reflection file limit exceeded (4096 descriptors)")
				}
				seen[name] = true
				set.File = append(set.File, file)
			}
		}
	}
	if err := <-sendErr; err != nil && err != io.EOF {
		return nil, upstream("reflection fetch failed: " + rpcMessage(err))
	}
	if len(set.File) == 0 {
		return nil, upstream("no file descriptors returned by reflection")
	}
	files, err := protodesc.NewFiles(set)
	if err != nil {
		return nil, invalid("descriptor build: " + err.Error())
	}
	p := &descriptorPool{files: files}
	for _, f := range set.File {
		d, err := files.FindFileByPath(f.GetName())
		if err != nil {
			return nil, invalid("descriptor build: " + err.Error())
		}
		for i := 0; i < d.Services().Len(); i++ {
			p.services = append(p.services, d.Services().Get(i))
		}
	}
	return p, nil
}
