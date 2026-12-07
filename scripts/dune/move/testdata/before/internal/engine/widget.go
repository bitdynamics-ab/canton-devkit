package engine

import "strings"

type Widget struct {
	Name  string
	Count int
}

func NewWidget(name string) Widget {
	return Widget{Name: strings.ToUpper(Run(name)), Count: Limit}
}

func (w Widget) Label() string {
	return w.Name
}
