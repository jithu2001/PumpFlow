package httpapi

import "testing"

func TestCSVFormulaProtection(t *testing.T) {
	for _, v := range []string{"=1+1", " +cmd", "@user", "-2"} {
		if got := csvText(v); got == v {
			t.Errorf("formula-looking value was not escaped: %q", v)
		}
	}
	if got := csvText("Diesel"); got != "Diesel" {
		t.Fatal(got)
	}
}
