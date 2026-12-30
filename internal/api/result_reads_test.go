package api

// count is how many object requests storage has served.
func (o *resultObjects) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.reads
}
