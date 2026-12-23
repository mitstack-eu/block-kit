package main

import (
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/operator"
	"github.com/mitstack-eu/block-kit/webhook"
)

func main() {
	operator.Main(func(jwksURL string, logs *webhook.LogBuffer) (handler.Config, error) {
		cfg, err := newConfig(newHetzner(hetznerAPI), logs)
		cfg.JWKSURL = jwksURL
		return cfg, err
	})
}
