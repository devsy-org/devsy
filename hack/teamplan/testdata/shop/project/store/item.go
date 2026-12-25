package store

type Item struct {
	Name string
	Qty  int
}

func Count(items []Item) int {
	total := 0
	for _, item := range items {
		total += item.Qty
	}
	return total
}
