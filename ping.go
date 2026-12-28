package seatify

import (
	"context"
	"net/http"
	"time"
)

// Ping is the answer of [LicenseClient.Ping].
type Ping struct {
	// Product is the product that the publishable key belongs to.
	Product Product

	// SignedAt is the date that the License API signed the answer.
	SignedAt time.Time
}

// Product is the product of a publishable key.
type Product struct {
	ID string `json:"id"`

	// Name is the name of the product, such as "Atlas Server".
	Name string `json:"name"`

	// Code is the code of the product, such as "ATLAS".
	Code string `json:"code"`
}

// Ping checks that the publishable key is valid and that the License API can be reached. It
// returns [ErrInvalidPublishableKey] when no product has the key.
func (c *LicenseClient) Ping(ctx context.Context) (Ping, error) {
	var answer struct {
		Product Product `json:"product"`
	}

	signedAt, err := c.send(ctx, http.MethodGet, "v1/ping", nil, &answer)
	if err != nil {
		return Ping{}, err
	}

	if answer.Product.ID == "" {
		return Ping{}, ErrUnreadableAnswer
	}

	return Ping{Product: answer.Product, SignedAt: signedAt}, nil
}
