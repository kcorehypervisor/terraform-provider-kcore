package provider

import "testing"

func TestParseAPIInfo(t *testing.T) {
	// field 1 string "0.9.1", field 2 varint 1, field 5 message { field 1 "core" }
	buf := []byte{
		0x0a, 0x05, '0', '.', '9', '.', '1',
		0x10, 0x01,
		0x2a, 0x06, 0x0a, 0x04, 'c', 'o', 'r', 'e',
	}
	version, generation, features := parseAPIInfo(buf)
	if version != "0.9.1" || generation != 1 || len(features) != 1 || features[0] != "core" {
		t.Fatalf("got %q gen=%d features=%v", version, generation, features)
	}
}
