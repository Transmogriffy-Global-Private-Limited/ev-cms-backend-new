package workerobs

import (
	"errors"
	"fmt"
	"testing"
)

func TestSplit(t *testing.T) {
	bill, down := Item(errors.New("bill")), errors.New("database down")
	for name, test := range map[string]struct {
		err   error
		fault error
		items int
	}{
		"nothing":            {nil, nil, 0},
		"no failure to mark": {Item(nil), nil, 0},
		"one item":           {bill, nil, 1},
		"fault":              {down, down, 0},
		"wrapped fault":      {fmt.Errorf("list: %w", down), down, 0},
		"wrapped items":      {fmt.Errorf("2 failed: %w", errors.Join(bill, Item(down))), nil, 2},
		"both":               {errors.Join(bill, fmt.Errorf("pass: %w", errors.Join(bill, down))), down, 2},
	} {
		fault, items := Split(test.err)
		if items != test.items || !errors.Is(fault, test.fault) || (fault == nil) != (test.fault == nil) {
			t.Errorf("%s: fault = %v, items = %d", name, fault, items)
		}
	}
}
