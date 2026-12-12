package protocol

import "slices"

const Version = "biv/1"

type Feature string

var Features = []Feature{}

func CommonFeatures(engine, client []Feature) []Feature {
	common := make([]Feature, 0, len(engine))
	for _, f := range engine {
		if slices.Contains(client, f) && !slices.Contains(common, f) {
			common = append(common, f)
		}
	}
	return common
}
