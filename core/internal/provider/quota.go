package provider

import (
	"context"
	"errors"
	"time"
)

type Quota struct {
	Windows []QuotaWindow
}

type QuotaWindow struct {
	Name        string
	UsedPercent float64
	Minutes     int
	ResetAt     time.Time
}

type QuotaReader interface {
	ReadQuota(context.Context, Credential) (*Quota, error)
}

func QuotaOf(err error) *Quota {
	var response *HTTPError
	if errors.As(err, &response) {
		return response.Quota
	}
	return nil
}
