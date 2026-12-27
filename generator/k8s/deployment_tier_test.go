package k8s

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

type tierTestDeploymentYAML struct {
	Metadata struct {
		Labels map[string]string `yaml:"labels"`
	} `yaml:"metadata"`
	Spec struct {
		Selector struct {
			MatchLabels map[string]string `yaml:"matchLabels"`
		} `yaml:"selector"`
		Template struct {
			Metadata struct {
				Labels map[string]string `yaml:"labels"`
			} `yaml:"metadata"`
		} `yaml:"template"`
	} `yaml:"spec"`
}

func TestK8sDeploymentTierOptionsCoverDocumentedTiers(t *testing.T) {
	for _, want := range []string{"service", "aggregator", "orchestrator", "worker", "middleware", "custom"} {
		found := 0
		for _, option := range k8sDeploymentTierOptions {
			if option.name == want {
				found++
			}
		}
		if found != 1 {
			t.Errorf("tier %q: got %d options, want exactly 1", want, found)
		}
	}
}

func TestGenerateK8sDeploymentFileEmitsSelectedTierLabels(t *testing.T) {
	tempDir := t.TempDir()

	tiers := []string{"service", "aggregator", "orchestrator", "worker", "middleware", "edge-cache"}
	for _, tier := range tiers {
		t.Run(tier, func(t *testing.T) {
			t.Chdir(tempDir)
			if err := GenerateK8sDeploymentFile(tier, "test-namespace", "myapp"); err != nil {
				t.Fatalf("generate deployment for tier %q: %v", tier, err)
			}

			for _, env := range []string{k8sEnvRemote, k8sEnvLocal} {
				raw, err := os.ReadFile(filepath.Join(k8sManifestFolder, "myapp", env+"-"+k8sDeploymentFile))
				if err != nil {
					t.Fatalf("read %s deployment file: %v", env, err)
				}

				var doc tierTestDeploymentYAML
				if err := yaml.Unmarshal(raw, &doc); err != nil {
					t.Fatalf("parse %s deployment file: %v", env, err)
				}

				if got := doc.Metadata.Labels["tier"]; got != tier {
					t.Errorf("%s deployment metadata tier: got %q, want %q", env, got, tier)
				}
				if got := doc.Spec.Template.Metadata.Labels["tier"]; got != tier {
					t.Errorf("%s deployment template tier: got %q, want %q", env, got, tier)
				}
				for key, value := range doc.Spec.Selector.MatchLabels {
					if got := doc.Spec.Template.Metadata.Labels[key]; got != value {
						t.Errorf("%s deployment selector label %q=%q does not match pod template label %q", env, key, value, got)
					}
				}
				if tierValue, ok := doc.Spec.Selector.MatchLabels["tier"]; ok {
					t.Errorf("%s deployment selector must not contain tier label, got %q (tier stays out of the immutable selector, app only)", env, tierValue)
				}
				if doc.Metadata.Labels["app"] != "myapp" ||
					doc.Spec.Template.Metadata.Labels["app"] != "myapp" ||
					doc.Spec.Selector.MatchLabels["app"] != "myapp" {
					t.Errorf("%s deployment app label: metadata %q, template %q, selector %q, want %q in all three",
						env, doc.Metadata.Labels["app"], doc.Spec.Template.Metadata.Labels["app"], doc.Spec.Selector.MatchLabels["app"], "myapp")
				}
			}
		})
	}
}
