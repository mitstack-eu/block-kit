module github.com/mitstack-eu/block-kit/examples/hetzner-firewall

go 1.26.0

require github.com/mitstack-eu/block-kit v0.4.0

require (
	github.com/mitstack-eu/block-kit/helpers/healthz v0.1.0 // indirect
	golang.org/x/crypto v0.60.0 // indirect
	golang.org/x/net v0.64.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

// This line builds the example against the kit beside it; a copy deletes it and runs go mod tidy.
replace github.com/mitstack-eu/block-kit => ../..
