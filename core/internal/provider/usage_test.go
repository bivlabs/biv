package provider_test

import (
	"encoding/json"
	"errors"
	"math"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestUsagePartitionsAndUnknownCounters(t *testing.T) {
	total, ordinary, output, read, write, zero := int64(12000), int64(1000), int64(200), int64(4000), int64(7000), int64(0)
	for _, test := range []struct {
		name               string
		provider           provider.Name
		input, read, write *int64
		want               string
	}{
		{"OpenAI partition", provider.OpenAI, &total, &read, &write, `{"total_input_tokens":12000,"ordinary_input_tokens":1000,"cache_read_tokens":4000,"cache_write_tokens":7000,"output_tokens":200}`},
		{"Claude partition", provider.Anthropic, &ordinary, &read, &write, `{"total_input_tokens":12000,"ordinary_input_tokens":1000,"cache_read_tokens":4000,"cache_write_tokens":7000,"output_tokens":200}`},
		{"OpenAI unknown writes", provider.OpenAI, &total, &read, nil, `{"total_input_tokens":12000,"ordinary_input_tokens":null,"cache_read_tokens":4000,"cache_write_tokens":null,"output_tokens":200}`},
		{"Claude unknown reads", provider.Anthropic, &ordinary, nil, &zero, `{"total_input_tokens":null,"ordinary_input_tokens":1000,"cache_read_tokens":null,"cache_write_tokens":0,"output_tokens":200}`},
		{"OpenAI measured zero", provider.OpenAI, &zero, &zero, &zero, `{"total_input_tokens":0,"ordinary_input_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0,"output_tokens":200}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			usage, err := provider.ParseUsage(test.provider, test.input, &output, test.read, test.write)
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(usage.Normalized)
			if err != nil || string(got) != test.want {
				t.Fatalf("normalized usage = %s, %v", got, err)
			}
		})
	}
}

func TestUsageRejectsImpossibleCounters(t *testing.T) {
	negative, zero, one, maximum := int64(-1), int64(0), int64(1), int64(math.MaxInt64)
	for _, name := range []provider.Name{provider.OpenAI, provider.Anthropic} {
		for field := range 4 {
			counts := []*int64{&one, &one, &zero, &zero}
			counts[field] = &negative
			if _, err := provider.ParseUsage(name, counts[0], counts[1], counts[2], counts[3]); !errors.Is(err, provider.ErrInvalidUsage) {
				t.Fatalf("%s accepted negative counter %d: %v", name, field, err)
			}
		}
	}
	if _, err := provider.ParseUsage(provider.OpenAI, &one, &zero, &one, &one); !errors.Is(err, provider.ErrInvalidUsage) {
		t.Fatalf("overlapping OpenAI counts accepted: %v", err)
	}
	if _, err := provider.ParseUsage(provider.Anthropic, &maximum, &zero, &one, &zero); !errors.Is(err, provider.ErrInvalidUsage) {
		t.Fatalf("overflowed Claude total accepted: %v", err)
	}
}
