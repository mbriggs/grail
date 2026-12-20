// Command grailvet runs Grail checks through go vet -vettool.
package main

import (
	"github.com/mbriggs/grail/tools/graillint"
	"golang.org/x/tools/go/analysis/unitchecker"
)

func main() { unitchecker.Main(graillint.Analyzer) }
