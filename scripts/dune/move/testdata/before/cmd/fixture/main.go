package main

import (
	"fmt"

	"example.com/fixture/internal/engine"
	"example.com/fixture/internal/ui/term"
)

func main() {
	w := engine.NewWidget("demo")
	fmt.Println(term.Bold(w.Label()), engine.Format(" x "))
}
