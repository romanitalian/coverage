package calc

import "testing"

func TestCalc(t *testing.T) {
	var a Acc
	a.Add(2)
	if a.Value() != 2 {
		t.Fatal("add")
	}
	if q, err := Div(4, 2); q != 2 || err != nil {
		t.Fatal("div")
	}
	if Classify(-1) != "negative" || Classify(5) != "positive" {
		t.Fatal("classify")
	}
	Empty()
}
