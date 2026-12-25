package store

import "testing"

func TestCount(t *testing.T) {
	if got := Count([]Item{{Name: "nut", Qty: 2}, {Name: "bolt", Qty: 3}}); got != 5 {
		t.Fatalf("Count = %d", got)
	}
}

func TestEveryFormatRenders(t *testing.T) {
	for _, format := range Formats {
		if _, err := Render(format, []Item{{Name: "nut", Qty: 2}}); err != nil {
			t.Fatalf("format %s is listed but does not render: %v", format, err)
		}
	}
}
