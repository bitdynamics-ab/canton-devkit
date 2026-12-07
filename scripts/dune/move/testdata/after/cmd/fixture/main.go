package main

import (
	"fmt"

	"example.com/fixture/internal/features/widget"
	"example.com/fixture/internal/platform/term"
	"example.com/fixture/internal/platform/text"
)

func main() {
	w := widget.NewWidget("demo")
	fmt.Println(term.Bold(w.Label()), text.Format(" x "))
}
