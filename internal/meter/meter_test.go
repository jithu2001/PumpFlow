package meter

import "testing"

func TestParseLitres(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int64
		bad  bool
	}{{"0", 0, false}, {"123.4", 123400, false}, {"12.034", 12034, false}, {"1.0000", 0, true}, {"-1", 0, true}, {"1e3", 0, true}, {".1", 0, true}, {" 1", 0, true}, {"9223372036854776", 0, true}} {
		got, e := ParseLitres(tc.in)
		if (e != nil) != tc.bad || (!tc.bad && got != tc.want) {
			t.Errorf("%q = %d, %v", tc.in, got, e)
		}
	}
}
func TestNormalized(t *testing.T) {
	_, _, e := normalized([]Reading{{1, "1"}, {1, "1"}})
	if e == nil {
		t.Fatal("duplicate nozzle accepted")
	}
}
