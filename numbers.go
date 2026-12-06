package olostep

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// maxSafeInteger is the largest integer that the API accepts in integer
// fields and query parameters: 2^53-1.
const maxSafeInteger = 9_007_199_254_740_991

// maxInt64Digits is the number of decimal digits of the largest int64.
const maxInt64Digits = 19

// maxExponent bounds a decimal exponent. Any larger exponent has the same
// effect in the checks below, and the bound keeps the arithmetic in range.
const maxExponent int64 = 1 << 40

// jsonNumberPattern is the grammar of a JSON number.
var jsonNumberPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

// decimal is a JSON number as digits times a power of ten. digits has no
// leading or trailing zeros, and it is empty for zero.
type decimal struct {
	negative bool
	digits   string
	exponent int64
}

// parseDecimal splits a JSON number exactly, without floating point.
func parseDecimal(text string) (decimal, bool) {
	if !jsonNumberPattern.MatchString(text) {
		return decimal{}, false
	}
	var d decimal
	if strings.HasPrefix(text, "-") {
		d.negative, text = true, text[1:]
	}
	mantissa, exponentText := text, "0"
	if i := strings.IndexAny(text, "eE"); i >= 0 {
		mantissa, exponentText = text[:i], text[i+1:]
	}
	whole, fraction := mantissa, ""
	if i := strings.IndexByte(mantissa, '.'); i >= 0 {
		whole, fraction = mantissa[:i], mantissa[i+1:]
	}
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return decimal{}, true
	}
	exponent, err := strconv.ParseInt(exponentText, 10, 64)
	if err != nil || exponent > maxExponent || exponent < -maxExponent {
		exponent = maxExponent
		if strings.HasPrefix(exponentText, "-") {
			exponent = -maxExponent
		}
	}
	d.digits = strings.TrimRight(digits, "0")
	d.exponent = exponent + int64(len(digits)-len(d.digits)) - int64(len(fraction))
	return d, true
}

// integerDigits is the number of digits before the decimal point.
func (d decimal) integerDigits() int64 { return int64(len(d.digits)) + d.exponent }

// ExactInt64 converts a JSON number with a whole value, such as 3, 3.0,
// 30e-1, or 3e0, to an int64 without rounding. It reports false for a
// fraction, for text that is not a JSON number, and for a value outside the
// int64 range. Unlike json.Number.Int64, it accepts every way to write a
// whole number.
func ExactInt64(n json.Number) (int64, bool) {
	d, ok := parseDecimal(string(n))
	if !ok {
		return 0, false
	}
	if d.digits == "" {
		return 0, true
	}
	if d.exponent < 0 || d.integerDigits() > maxInt64Digits {
		return 0, false
	}
	text := d.digits + strings.Repeat("0", int(d.exponent))
	if d.negative {
		text = "-" + text
	}
	value, err := strconv.ParseInt(text, 10, 64)
	return value, err == nil
}

// inSafeRange reports whether value is from -(2^53-1) to 2^53-1.
func inSafeRange(value int64) bool { return value >= -maxSafeInteger && value <= maxSafeInteger }

// isNumberLiteral reports whether data is a JSON number, not a string or another value.
func isNumberLiteral(data []byte) bool { return jsonNumberPattern.Match(bytes.TrimSpace(data)) }

// numberField reads an optional JSON number field. An absent field and
// null give nil; a string or another value is refused.
func numberField(name string, raw json.RawMessage) (*json.Number, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	if !isNumberLiteral(raw) {
		return nil, &fieldError{name, fmt.Errorf("%s must be a JSON number", name)}
	}
	number := json.Number(bytes.TrimSpace(raw))
	return &number, nil
}

// wholeNumberField reads an optional JSON integer field exactly. Whole
// numbers written as 2.0 or 2e0 are accepted, as JSON Schema integers.
func wholeNumberField(name string, raw json.RawMessage) (*int64, error) {
	number, err := numberField(name, raw)
	if err != nil || number == nil {
		return nil, err
	}
	value, whole := ExactInt64(*number)
	if !whole {
		return nil, &fieldError{name, fmt.Errorf("%s must be a whole number in the int64 range", name)}
	}
	return &value, nil
}
