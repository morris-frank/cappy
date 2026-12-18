package redact

// Scanners is how many lines g scans at once, over every Redact together.
func Scanners(g *Gitleaks) int { return cap(g.slots) }
