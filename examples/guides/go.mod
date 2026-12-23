module github.com/mbriggs/grail/examples/guides

go 1.27.5

require (
	github.com/mbriggs/grail v0.0.0
	github.com/yuin/goldmark v1.8.7
	golang.org/x/net v0.64.0
)

require (
	github.com/jinzhu/inflection v1.0.0 // indirect
	github.com/stretchr/testify v1.11.1 // indirect
	go.uber.org/goleak v1.3.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

replace github.com/mbriggs/grail => ../..
