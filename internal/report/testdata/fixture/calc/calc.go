package calc

import "errors"

// double is a package-level function literal: go test -cover counts it,
// go tool cover -func does not (it is not a function declaration).
var double = func(x int) int { return x * 2 }

type Acc struct{ n int }

func (a *Acc) Add(x int) { a.n += x }

func (a Acc) Value() int { return a.n }

func Empty() {}

func Div(a, b int) (int, error) {
	if b == 0 { return 0, errors.New("division by zero") }
	// a comment inside the function body
	return a / b, nil
}

func Classify(n int) string {
	switch {
	case n < 0:
		return "negative"
	case n == 0:
		return "zero"
	}
	return "positive"
}

func Double(x int) int { return double(x) }

func Unused() int {
	x := 1
	x++
	return x
}
