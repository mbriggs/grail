package graillint

import (
	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"
)

type plugin struct{}

func init()                                        { register.Plugin("grail", newPlugin) }
func newPlugin(any) (register.LinterPlugin, error) { return plugin{}, nil }
func (plugin) BuildAnalyzers() ([]*analysis.Analyzer, error) {
	return []*analysis.Analyzer{Analyzer}, nil
}
func (plugin) GetLoadMode() string { return register.LoadModeTypesInfo }
