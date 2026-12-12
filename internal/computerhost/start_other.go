//go:build !darwin

package computerhost

func System() Starter { return nil }
