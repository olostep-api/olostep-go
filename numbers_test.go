package olostep

import (
	"encoding/json"
	"testing"
)

func TestExactInt64(t *testing.T) {
	whole := map[string]int64{
		"0": 0, "-0": 0, "0.0": 0, "0e999999999999999999999": 0, "2": 2, "2.0": 2, "2e0": 2, "2E+0": 2,
		"20e-1": 2, "0.2e1": 2, "-3.000": -3, "1e18": 1_000_000_000_000_000_000,
		"9223372036854775807": 9223372036854775807, "-9223372036854775808": -9223372036854775808,
		"9007199254740993": 9007199254740993,
	}
	for text, want := range whole {
		if got, ok := ExactInt64(json.Number(text)); !ok || got != want {
			t.Errorf("%s: got %d, %t", text, got, ok)
		}
	}
	for _, text := range []string{
		"2.5", "2.0000000000000001", "1e-1", "9223372036854775808", "1e19", "1e999999999999999999999",
		"1e-999999999999999999999", "", "abc", "01", "1.", ".5", "+1", "0x10", " 1", "1 ", "NaN", "Infinity",
	} {
		if got, ok := ExactInt64(json.Number(text)); ok {
			t.Errorf("%q accepted as %d", text, got)
		}
	}
}
