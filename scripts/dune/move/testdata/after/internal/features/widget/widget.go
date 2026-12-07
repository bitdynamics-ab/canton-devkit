package widget

import (
	"strings"

	"example.com/fixture/internal/engine"
)

type Widget struct {
	Name  string
	Count int
}

func NewWidget(name string) Widget {
	return Widget{Name: strings.ToUpper(engine.Run(name)), Count: engine.Limit}
}

func (w Widget) Label() string {
	return w.Name
}
