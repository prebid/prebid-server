package analyticsdeps

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDecodeConfig(t *testing.T) {
	type config struct {
		Enabled bool   `json:"enabled"`
		Count   int    `json:"count"`
		Delay   string `json:"refresh_delay"`
	}

	testCases := []struct {
		description string
		input       json.RawMessage
		expected    config
		expectError bool
	}{
		{
			description: "nil input",
		},
		{
			description: "null input",
			input:       json.RawMessage(`null`),
		},
		{
			description: "typed values",
			input:       json.RawMessage(`{"enabled":true,"count":5,"refresh_delay":"2h"}`),
			expected:    config{Enabled: true, Count: 5, Delay: "2h"},
		},
		{
			description: "string values, as set by environment variables",
			input:       json.RawMessage(`{"enabled":"true","count":"5"}`),
			expected:    config{Enabled: true, Count: 5},
		},
		{
			description: "value of wrong type",
			input:       json.RawMessage(`{"count":"many"}`),
			expectError: true,
		},
		{
			description: "malformed json",
			input:       json.RawMessage(`{`),
			expectError: true,
		},
	}

	for _, test := range testCases {
		t.Run(test.description, func(t *testing.T) {
			var result config
			err := DecodeConfig(test.input, &result)

			if test.expectError {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, test.expected, result)
		})
	}
}
