module example.com/secretleak-sample

go 1.26.0

require github.com/mitstack-eu/block-kit v0.4.0

require (
	golang.org/x/crypto v0.60.0 // indirect
	golang.org/x/net v0.64.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

replace github.com/mitstack-eu/block-kit => ../../../..
