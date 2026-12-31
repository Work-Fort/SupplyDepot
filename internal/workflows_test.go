// SPDX-License-Identifier: Apache-2.0

package internal

import (
	"os"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v3"
)

type workflowConcurrency struct {
	Group            string `yaml:"group"`
	CancelInProgress *bool  `yaml:"cancel-in-progress"`
}

// A newer push to a ref replaces its running CI, but never a running release:
// cancelling one could leave a tag without its artifacts.
func TestWorkflowConcurrency(t *testing.T) {
	for _, tc := range []struct {
		file, group string
		cancel      bool
	}{
		{"ci.yml", "${{ github.workflow }}-${{ github.ref }}", true},
		{"release.yml", "release-supply-depot", false},
	} {
		t.Run(tc.file, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("..", ".github", "workflows", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			var workflow struct {
				Concurrency workflowConcurrency `yaml:"concurrency"`
			}
			if err := yaml.Unmarshal(data, &workflow); err != nil {
				t.Fatal(err)
			}
			got := workflow.Concurrency
			if got.Group != tc.group {
				t.Errorf("concurrency.group = %q, want %q", got.Group, tc.group)
			}
			if got.CancelInProgress == nil {
				t.Fatal("concurrency.cancel-in-progress is not set")
			}
			if *got.CancelInProgress != tc.cancel {
				t.Errorf("concurrency.cancel-in-progress = %t, want %t", *got.CancelInProgress, tc.cancel)
			}
		})
	}
}
