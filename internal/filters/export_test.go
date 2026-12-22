package filters

// Duplicates is what the filter remembers, for the tests.
func (f *BuiltinFilter) Duplicates() *duplicateMemory { return f.duplicates }
