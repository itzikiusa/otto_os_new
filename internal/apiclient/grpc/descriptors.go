package grpcclient

import (
	"context"
	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"strings"
)

func invalid(s string) error  { return core.Error{Kind: core.Invalid, Detail: s} }
func upstream(s string) error { return core.Error{Kind: core.Upstream, Detail: s} }

type descriptorPool struct {
	files    *protoregistry.Files
	services []protoreflect.ServiceDescriptor
}

func (e *Engine) compile(ctx context.Context, source string) (*descriptorPool, error) {
	if strings.TrimSpace(source) == "" {
		return nil, invalid("empty .proto")
	}
	key := "proto:" + shaKey(source)
	if p, ok := e.pools.get(key); ok {
		return p, nil
	}
	e.compiles.Add(1)
	compiler := protocompile.Compiler{Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{Accessor: protocompile.SourceAccessorFromMap(map[string]string{"service.proto": source})})}
	files, err := compiler.Compile(ctx, "service.proto")
	if err != nil {
		return nil, invalid("proto parse error: " + err.Error())
	}
	p := &descriptorPool{files: new(protoregistry.Files)}
	var add func(protoreflect.FileDescriptor) error
	add = func(f protoreflect.FileDescriptor) error {
		if _, err := p.files.FindFileByPath(f.Path()); err == nil {
			return nil
		}
		for i := 0; i < f.Imports().Len(); i++ {
			if err := add(f.Imports().Get(i).FileDescriptor); err != nil {
				return err
			}
		}
		if err := p.files.RegisterFile(f); err != nil {
			return err
		}
		for i := 0; i < f.Services().Len(); i++ {
			p.services = append(p.services, f.Services().Get(i))
		}
		return nil
	}
	for _, f := range files {
		if err = add(f); err != nil {
			return nil, invalid("descriptor build error: " + err.Error())
		}
	}
	e.pools.put(key, p)
	return p, nil
}
func findMethod(p *descriptorPool, path string) protoreflect.MethodDescriptor {
	path = strings.TrimLeft(path, "/")
	i := strings.LastIndexByte(path, '/')
	if i < 0 {
		return nil
	}
	d, err := p.files.FindDescriptorByName(protoreflect.FullName(path[:i]))
	if err != nil {
		return nil
	}
	s, ok := d.(protoreflect.ServiceDescriptor)
	if !ok {
		return nil
	}
	return s.Methods().ByName(protoreflect.Name(path[i+1:]))
}
func describePool(p *descriptorPool) DescribeResponse {
	r := DescribeResponse{Services: []ServiceInfo{}}
	for _, s := range p.services {
		if strings.HasPrefix(string(s.FullName()), "grpc.reflection") {
			continue
		}
		info := ServiceInfo{Name: string(s.FullName()), Methods: []MethodInfo{}}
		for i := 0; i < s.Methods().Len(); i++ {
			m := s.Methods().Get(i)
			b, _ := sourceJSON(skeleton(m.Input(), 0), true)
			info.Methods = append(info.Methods, MethodInfo{Name: string(m.Name()), Full: "/" + string(s.FullName()) + "/" + string(m.Name()), InputType: string(m.Input().FullName()), OutputType: string(m.Output().FullName()), InputSchema: string(b), ClientStreaming: m.IsStreamingClient(), ServerStreaming: m.IsStreamingServer()})
		}
		r.Services = append(r.Services, info)
	}
	return r
}
func skeleton(m protoreflect.MessageDescriptor, depth int) *orderedjson.Object {
	out := orderedjson.New()
	for i := 0; i < m.Fields().Len(); i++ {
		f := m.Fields().Get(i)
		var value any
		switch {
		case f.IsList():
			value = []any{}
		case f.IsMap():
			value = map[string]any{}
		default:
			switch f.Kind() {
			case protoreflect.BoolKind:
				value = false
			case protoreflect.StringKind, protoreflect.BytesKind:
				value = ""
			case protoreflect.MessageKind, protoreflect.GroupKind:
				if depth >= 3 {
					value = map[string]any{}
				} else {
					value = skeleton(f.Message(), depth+1)
				}
			default:
				value = 0
			}
		}
		out.Set(f.JSONName(), value)
	}
	return out
}
func (e *Engine) Describe(ctx context.Context, r DescribeRequest) (DescribeResponse, error) {
	ctx, done, err := e.operation(ctx)
	if err != nil {
		return DescribeResponse{}, err
	}
	defer done()
	p, err := e.compile(ctx, r.Proto)
	if err != nil {
		return DescribeResponse{}, err
	}
	return describePool(p), nil
}
