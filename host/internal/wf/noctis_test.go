//go:build windows

package wf

import (
	"errors"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Tests for what noctis changed in the copy. They touch no engine, so they
// run unelevated.

// The enumeration flags are the bits of fwptypes.h.
func TestFilterEnumFlagValues(t *testing.T) {
	for _, c := range []struct {
		got, want filterEnumFlags
	}{
		{filterEnumFlagsBestTerminatingMatch, 0x01},
		{filterEnumFlagsSorted, 0x02},
		{filterEnumFlagsBootTimeOnly, 0x04},
		{filterEnumFlagsIncludeBootTime, 0x08},
		{filterEnumFlagsIncludeDisabled, 0x10},
	} {
		if c.got != c.want {
			t.Errorf("%#x, want %#x", c.got, c.want)
		}
	}
	if filterEnumTypeOverlapping != 1 {
		t.Errorf("FWP_FILTER_ENUM_OVERLAPPING is %d", filterEnumTypeOverlapping)
	}
}

// A self-relative descriptor, as SecurityDescriptorFromString makes, is a
// condition value, and reads back as itself.
func TestSecurityDescriptorValue(t *testing.T) {
	const sddl = "O:SYG:SYD:(A;;CCRC;;;SY)"
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	var a arena
	defer a.Dispose()
	typ, val, err := toValue0(&a, sd, typeSecurityDescriptor)
	if err != nil {
		t.Fatal(err)
	}
	if typ != dataTypeSecurityDescriptor {
		t.Fatalf("type %s", typ)
	}
	// val points into the arena, off the Go heap; read it as the library does.
	if bb := *(**fwpByteBlob)(unsafe.Pointer(&val)); bb.Size != sd.Length() {
		t.Fatalf("blob of %d bytes, descriptor of %d", bb.Size, sd.Length())
	}
	v := fwpValue0{Type: typ, Value: val}
	back, err := fromValue0(&v, typeSecurityDescriptor)
	if err != nil {
		t.Fatal(err)
	}
	if s := back.(*windows.SECURITY_DESCRIPTOR).String(); s != sd.String() {
		t.Fatalf("read back %q, want %q", s, sd.String())
	}
}

// A condition this package cannot read fails its own match only.
func TestUnreadableConditionIsAValueError(t *testing.T) {
	var a arena
	defer a.Dispose()
	conds := (*[3]fwpmFilterCondition0)(a.Alloc(3 * unsafe.Sizeof(fwpmFilterCondition0{})))
	// FWP_EMPTY on a known field, a field the layer has not, and a readable one.
	conds[0] = fwpmFilterCondition0{FieldKey: FieldIPProtocol, Value: fwpConditionValue0{Type: dataTypeEmpty}}
	conds[1] = fwpmFilterCondition0{FieldKey: FieldID{Data1: 0x1234}, Value: fwpConditionValue0{Type: dataTypeUint8}}
	conds[2] = fwpmFilterCondition0{FieldKey: FieldIPProtocol, Value: fwpConditionValue0{Type: dataTypeUint8, Value: 6}}
	ms := fromCondition0(&conds[0], 3, fieldTypes{FieldIPProtocol: typeUint8})
	if len(ms) != 3 {
		t.Fatalf("%d matches", len(ms))
	}
	var ve *ValueError
	for i := range 2 {
		if err, ok := ms[i].Value.(error); !ok || !errors.As(err, &ve) {
			t.Errorf("match %d: %v", i, ms[i])
		}
	}
	if v, ok := ms[2].Value.(uint8); !ok || v != 6 {
		t.Errorf("match 2: %v", ms[2])
	}
	// A rule in a layer the session does not know reads back too.
	if ms := fromCondition0(&conds[2], 1, nil); len(ms) != 1 {
		t.Fatalf("%d matches", len(ms))
	} else if _, ok := ms[0].Value.(*ValueError); !ok {
		t.Errorf("unknown layer: %v", ms[0])
	}
}

// The Go structs the engine reads and writes have the C layout of
// fwpmtypes.h on a 64-bit Windows. FWPM_FILTER0's offsets are the ones a live
// FwpmFilterEnum0 filled on Windows 11 arm64 (filterId at 176,
// effectiveWeight at 184, 200 bytes in all).
func TestFilter0Layout(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("the offsets are for a 64-bit Windows")
	}
	var f fwpmFilter0
	for _, c := range []struct {
		name      string
		got, want uintptr
	}{
		{"sizeof FWPM_FILTER0", unsafe.Sizeof(f), 200},
		{"weight", unsafe.Offsetof(f.Weight), 96},
		{"action", unsafe.Offsetof(f.Action), 128},
		{"rawContext", unsafe.Offsetof(f.Context), 152},
		{"reserved", unsafe.Offsetof(f.Reserved), 168},
		{"filterId", unsafe.Offsetof(f.FilterID), 176},
		{"effectiveWeight", unsafe.Offsetof(f.EffectiveWeight), 184},
		{"sizeof FWPM_FILTER_CONDITION0", unsafe.Sizeof(fwpmFilterCondition0{}), 40},
		{"sizeof FWPM_SUBLAYER0", unsafe.Sizeof(fwpmSublayer0{}), 72},
		{"sizeof FWPM_PROVIDER0", unsafe.Sizeof(fwpmProvider0{}), 64},
		{"sizeof FWPM_FILTER_ENUM_TEMPLATE0", unsafe.Sizeof(fwpmFilterEnumTemplate0{}), 72},
	} {
		if c.got != c.want {
			t.Errorf("%s: %d, want %d", c.name, c.got, c.want)
		}
	}
}
