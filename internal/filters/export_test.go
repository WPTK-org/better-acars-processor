package filters

import "github.com/expr-lang/expr/vm"

// Duplicates is what the filter remembers, for the tests.
func (f *BuiltinFilter) Duplicates() *duplicateMemory { return f.duplicates }

// Program is the filter's compiled Expression, for the tests.
func (f *BuiltinFilter) Program() *vm.Program { return f.program }
