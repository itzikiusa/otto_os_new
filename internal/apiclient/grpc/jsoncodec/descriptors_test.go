package jsoncodec

import (
	"context"
	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
	"testing"
)

func compileTestMessage(t *testing.T, source, name string) (protoreflect.MessageDescriptor, *dynamicpb.Types) {
	t.Helper()
	compiler := protocompile.Compiler{Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{Accessor: protocompile.SourceAccessorFromMap(map[string]string{"extra.proto": source})})}
	files, err := compiler.Compile(context.Background(), "extra.proto")
	if err != nil {
		t.Fatal(err)
	}
	registry := new(protoregistry.Files)
	var add func(protoreflect.FileDescriptor)
	add = func(file protoreflect.FileDescriptor) {
		if _, e := registry.FindFileByPath(file.Path()); e == nil {
			return
		}
		for i := 0; i < file.Imports().Len(); i++ {
			add(file.Imports().Get(i).FileDescriptor)
		}
		if err := registry.RegisterFile(file); err != nil {
			t.Fatal(err)
		}
	}
	add(files[0])
	d, err := registry.FindDescriptorByName(protoreflect.FullName(name))
	if err != nil {
		t.Fatal(err)
	}
	return d.(protoreflect.MessageDescriptor), dynamicpb.NewTypes(registry)
}
