package workspace

import "slices"

type Tabs[T any] struct {
	Items  []*T
	Active int
}

func (t *Tabs[T]) Current() *T {
	if t.Active < 0 || t.Active >= len(t.Items) {
		return nil
	}
	return t.Items[t.Active]
}

func (t *Tabs[T]) Remove(index int) {
	if index < 0 || index >= len(t.Items) {
		return
	}
	t.Items = slices.Delete(t.Items, index, index+1)
	switch {
	case len(t.Items) == 0:
		t.Active = 0
	case index < t.Active:
		t.Active--
	case t.Active >= len(t.Items):
		t.Active = len(t.Items) - 1
	}
}

func (t *Tabs[T]) Move(from, to int) {
	if from < 0 || from >= len(t.Items) || to < 0 || to >= len(t.Items) || from == to {
		return
	}
	active, item := t.Current(), t.Items[from]
	t.Items = slices.Delete(t.Items, from, from+1)
	t.Items = slices.Insert(t.Items, to, item)
	if idx := slices.Index(t.Items, active); idx >= 0 {
		t.Active = idx
	} else {
		t.Active = 0
	}
}

func (t *Tabs[T]) RestoreOrder(order []*T) {
	if len(t.Items) == 0 {
		t.Active = 0
		return
	}
	active := t.Current()
	live := make(map[*T]bool, len(t.Items))
	for _, item := range t.Items {
		live[item] = true
	}
	next := make([]*T, 0, len(t.Items))
	seen := make(map[*T]bool, len(t.Items))
	for _, item := range order {
		if live[item] && !seen[item] {
			next = append(next, item)
			seen[item] = true
		}
	}
	for _, item := range t.Items {
		if !seen[item] {
			next = append(next, item)
			seen[item] = true
		}
	}
	t.Items = next
	if idx := slices.Index(t.Items, active); idx >= 0 {
		t.Active = idx
	} else {
		t.Active = 0
	}
}
