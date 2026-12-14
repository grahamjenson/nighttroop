package types

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A FlexibleFloat64 is read from a JSON number or from a number in a string, as Nightscout clients send both, and
// anything else is refused as the wrong type
func TestFlexibleFloat64ReadsNumbersAndNumericStrings(t *testing.T) {
	tests := []struct {
		sent string
		want float64
		bad  bool
	}{
		{sent: `0`, want: 0},
		{sent: `120`, want: 120},
		{sent: `-0.05`, want: -0.05},
		{sent: `5.5`, want: 5.5},
		{sent: `1e3`, want: 1000},
		{sent: `1.5E-2`, want: 0.015},
		{sent: `-1e-7`, want: -1e-7},
		{sent: `1766000000000`, want: 1766000000000},
		{sent: `0.1234567890123456789`, want: 0.12345678901234568},
		{sent: `"7.2"`, want: 7.2},
		{sent: `"-3"`, want: -3},
		{sent: `"1e2"`, want: 100},
		// A number too large for a float64 is refused, not kept as infinity
		{sent: `1e999`, bad: true},
		{sent: `-1e999`, bad: true},
		{sent: `"abc"`, bad: true},
		{sent: `""`, bad: true},
		{sent: `true`, bad: true},
		{sent: `[1]`, bad: true},
		{sent: `{"a":1}`, bad: true},
	}
	for _, test := range tests {
		t.Run(test.sent, func(t *testing.T) {
			var got struct {
				Value   FlexibleFloat64    `json:"value"`
				Pointer *FlexibleFloat64   `json:"pointer"`
				Values  []*FlexibleFloat64 `json:"values"`
			}
			err := json.Unmarshal([]byte(`{"value":`+test.sent+`,"pointer":`+test.sent+`,"values":[`+test.sent+`, `+test.sent+`]}`), &got)
			if test.bad {
				var typeErr *json.UnmarshalTypeError
				require.ErrorAs(t, err, &typeErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, test.want, got.Value.Float64())
			require.Equal(t, test.want, *got.Pointer.Float64p())
			require.Len(t, got.Values, 2)
			require.Equal(t, test.want, got.Values[1].Float64())
			require.False(t, math.Signbit(got.Value.Float64()) != math.Signbit(test.want))
		})
	}

	// A null leaves a pointer nil, as a field that was not sent
	var got struct {
		Pointer *FlexibleFloat64 `json:"pointer"`
	}
	require.NoError(t, json.Unmarshal([]byte(`{"pointer":null}`), &got))
	require.Nil(t, got.Pointer)
}

// BenchmarkFlexibleFloat64Predictions reads the 72 numbers of one prediction of a loop's device status, 6 hours at one
// each 5 minutes: Loop sends one such list with each status, and Trio and AAPS four
func BenchmarkFlexibleFloat64Predictions(b *testing.B) {
	values := make([]string, 72)
	for i := range values {
		values[i] = "123.456789"
	}
	sent := []byte("[" + strings.Join(values, ",") + "]")
	b.ReportAllocs()
	for b.Loop() {
		var got []*FlexibleFloat64
		if err := json.Unmarshal(sent, &got); err != nil {
			b.Fatal(err)
		}
	}
}
