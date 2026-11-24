// Package schema validates native requests against the pinned WoWSims schema.
package schema

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

//go:embed forever.pb
var descriptorBytes []byte

//go:embed manifest.json
var manifestBytes []byte

var loadOnce sync.Once
var registry *protoregistry.Files
var descriptor protoreflect.MessageDescriptor
var databaseDescriptor protoreflect.MessageDescriptor
var revision string
var loadError error

func load() {
	var manifest struct {
		Revision string `json:"engine_revision"`
		SHA256   string `json:"descriptor_sha256"`
	}
	if loadError = json.Unmarshal(manifestBytes, &manifest); loadError != nil {
		return
	}
	digest := sha256.Sum256(descriptorBytes)
	if hex.EncodeToString(digest[:]) != manifest.SHA256 {
		loadError = fmt.Errorf("embedded native descriptor checksum mismatch")
		return
	}
	var set descriptorpb.FileDescriptorSet
	if loadError = proto.Unmarshal(descriptorBytes, &set); loadError != nil {
		return
	}
	files, err := protodesc.NewFiles(&set)
	if err != nil {
		loadError = err
		return
	}
	registry = files
	message, err := files.FindDescriptorByName("proto.RaidSimRequest")
	if err != nil {
		loadError = err
		return
	}
	var ok bool
	descriptor, ok = message.(protoreflect.MessageDescriptor)
	if !ok {
		loadError = fmt.Errorf("native descriptor has no RaidSimRequest message")
		return
	}
	message, err = files.FindDescriptorByName("proto.UIDatabase")
	if err != nil {
		loadError = err
		return
	}
	databaseDescriptor, ok = message.(protoreflect.MessageDescriptor)
	if !ok {
		loadError = fmt.Errorf("native descriptor has no UIDatabase message")
		return
	}
	revision = manifest.Revision
}

// Database decodes the exact binary database embedded by a with_db engine.
func Database(data []byte, engineRevision string) (protoreflect.Message, error) {
	if err := Verify(engineRevision); err != nil {
		return nil, err
	}
	message := dynamicpb.NewMessage(databaseDescriptor)
	if err := proto.Unmarshal(data, message); err != nil {
		return nil, err
	}
	return message.ProtoReflect(), nil
}

// Normalize checks every nested field and type and returns deterministic JSON
// bytes. A protobuf round trip also resolves enum and snake_case aliases.
func Normalize(input []byte, engineRevision string) ([]byte, error) {
	if err := Verify(engineRevision); err != nil {
		return nil, err
	}
	message := dynamicpb.NewMessage(descriptor)
	if err := (protojson.UnmarshalOptions{DiscardUnknown: false, RecursionLimit: 64}).Unmarshal(input, message); err != nil {
		return nil, err
	}
	data, err := protojson.Marshal(message)
	if err != nil {
		return nil, err
	}
	// Protobuf JSON does not promise stable formatting. Preserve JSON numbers
	// and sort object keys with encoding/json before hashing or saving input.
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func Verify(engineRevision string) error {
	loadOnce.Do(load)
	if loadError != nil {
		return loadError
	}
	if revision != engineRevision {
		return fmt.Errorf("native schema does not match the engine revision")
	}
	return nil
}

// BoolFields lists the boolean fields of a native message, by their JSON names, in
// declaration order: the buffs and debuffs a request can switch on. Fields that carry
// a value (a tristate, a spell power) are not included.
func BoolFields(engineRevision, message string) ([]string, error) {
	if err := Verify(engineRevision); err != nil {
		return nil, err
	}
	found, err := registry.FindDescriptorByName(protoreflect.FullName("proto." + message))
	if err != nil {
		return nil, err
	}
	descriptor, ok := found.(protoreflect.MessageDescriptor)
	if !ok {
		return nil, fmt.Errorf("%s is not a message", message)
	}
	var names []string
	fields := descriptor.Fields()
	for i := 0; i < fields.Len(); i++ {
		if field := fields.Get(i); field.Kind() == protoreflect.BoolKind && !field.IsList() {
			names = append(names, field.JSONName())
		}
	}
	return names, nil
}

// SwitchFields lists, in the message's own field order, the JSON names of its singular bool fields, of those of its
// singular int32 fields that ranked names (a buff whose value is a rank) holds, and of those of its TristateEffect fields
// that tristate names.
func SwitchFields(engineRevision, message string, ranked, tristate map[string]bool) ([]string, error) {
	if err := Verify(engineRevision); err != nil {
		return nil, err
	}
	found, err := registry.FindDescriptorByName(protoreflect.FullName("proto." + message))
	if err != nil {
		return nil, err
	}
	descriptor, ok := found.(protoreflect.MessageDescriptor)
	if !ok {
		return nil, fmt.Errorf("%s is not a message", message)
	}
	var names []string
	fields := descriptor.Fields()
	for i := 0; i < fields.Len(); i++ {
		field := fields.Get(i)
		if field.IsList() {
			continue
		}
		isTristate := field.Kind() == protoreflect.EnumKind && field.Enum().FullName() == "proto.TristateEffect"
		if field.Kind() == protoreflect.BoolKind || field.Kind() == protoreflect.Int32Kind && ranked[field.JSONName()] ||
			isTristate && tristate[field.JSONName()] {
			names = append(names, field.JSONName())
		}
	}
	return names, nil
}

// Int32Fields lists the JSON names of a native message's singular int32 fields, such as the buffs whose value picks a
// rank (Grace of Air Totem: 1 is the trainer's top rank, 2 the book rank).
func Int32Fields(engineRevision, message string) ([]string, error) {
	if err := Verify(engineRevision); err != nil {
		return nil, err
	}
	found, err := registry.FindDescriptorByName(protoreflect.FullName("proto." + message))
	if err != nil {
		return nil, err
	}
	descriptor, ok := found.(protoreflect.MessageDescriptor)
	if !ok {
		return nil, fmt.Errorf("%s is not a message", message)
	}
	var names []string
	fields := descriptor.Fields()
	for i := 0; i < fields.Len(); i++ {
		if field := fields.Get(i); field.Kind() == protoreflect.Int32Kind && !field.IsList() {
			names = append(names, field.JSONName())
		}
	}
	return names, nil
}

// NormalizeMessage checks one native message, such as "Target", against the pinned schema and returns it as
// deterministic JSON. Unknown fields and wrong types are errors.
func NormalizeMessage(input []byte, engineRevision, message string) ([]byte, error) {
	if err := Verify(engineRevision); err != nil {
		return nil, err
	}
	found, err := registry.FindDescriptorByName(protoreflect.FullName("proto." + message))
	if err != nil {
		return nil, err
	}
	descriptor, ok := found.(protoreflect.MessageDescriptor)
	if !ok {
		return nil, fmt.Errorf("%s is not a message", message)
	}
	value := dynamicpb.NewMessage(descriptor)
	if err := (protojson.UnmarshalOptions{DiscardUnknown: false, RecursionLimit: 16}).Unmarshal(input, value); err != nil {
		return nil, err
	}
	data, err := protojson.Marshal(value)
	if err != nil {
		return nil, err
	}
	var decoded any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&decoded); err != nil {
		return nil, err
	}
	return json.Marshal(decoded)
}

// EnumNames lists the value names of a native enum in declaration order.
func EnumNames(engineRevision, enum string) ([]string, error) {
	if err := Verify(engineRevision); err != nil {
		return nil, err
	}
	found, err := registry.FindDescriptorByName(protoreflect.FullName("proto." + enum))
	if err != nil {
		return nil, err
	}
	descriptor, ok := found.(protoreflect.EnumDescriptor)
	if !ok {
		return nil, fmt.Errorf("%s is not an enum", enum)
	}
	var names []string
	for i := 0; i < descriptor.Values().Len(); i++ {
		names = append(names, string(descriptor.Values().Get(i).Name()))
	}
	return names, nil
}
