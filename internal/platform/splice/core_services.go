package splice

var coreServices = []string{"canton", "splice", "postgres", "nginx"}

func CoreServices() []string {
	out := make([]string, len(coreServices))
	copy(out, coreServices)
	return out
}
