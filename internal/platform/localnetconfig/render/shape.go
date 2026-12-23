package render

import "fmt"

type Shape struct {
	Major                string
	AdminAPIClientConfig bool
	CantonHealthHTTP     bool
}

var shapes = []Shape{
	{Major: "0.9"},
	{Major: "0.10", AdminAPIClientConfig: true, CantonHealthHTTP: true},
}

func ShapeFor(major string) (Shape, error) {
	for _, s := range shapes {
		if s.Major == major {
			return s, nil
		}
	}
	return Shape{}, fmt.Errorf("LocalNet config files render for Splice 0.9.x and 0.10.x, not Splice %s", major)
}
