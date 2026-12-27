package k8s

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

type HelmChartCreateOptions struct {
	DryRun bool
}

type HelmChartPackageOptions struct {
	Destination string
	DryRun      bool
}

type helmChartMetadata struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version"`
}

func validateHelmChartPath(operation string, kind string, value string) error {
	if value == "" {
		return fmt.Errorf("helm chart %s: %s must not be empty", operation, kind)
	}
	if strings.HasPrefix(value, "-") {
		return fmt.Errorf("helm chart %s: %s %q must not start with '-'", operation, kind, value)
	}
	if strings.IndexByte(value, 0) >= 0 {
		return fmt.Errorf("helm chart %s: %s must not contain NUL", operation, kind)
	}
	return nil
}

func validateHelmChartReleaseName(releaseName string) error {
	if releaseName == "" {
		return errors.New("helm chart template: release name must not be empty")
	}
	if strings.HasPrefix(releaseName, "-") {
		return fmt.Errorf("helm chart template: release name %q must not start with '-'", releaseName)
	}
	if strings.ContainsAny(releaseName, " \t\r\n/") {
		return fmt.Errorf("helm chart template: release name %q must not contain whitespace or '/'", releaseName)
	}
	return nil
}

func ensureHelmChartCreateTarget(directory string) error {
	info, err := os.Lstat(directory)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("helm chart create: %s: %w", directory, err)
	}

	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Stat(directory)
		if err != nil {
			return fmt.Errorf("helm chart create: %s: %w", directory, err)
		}
		info = target
	}

	if !info.IsDir() {
		return fmt.Errorf("helm chart create: %s exists and is not a directory", directory)
	}

	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("helm chart create: %s: %w", directory, err)
	}
	if len(entries) > 0 {
		return fmt.Errorf("helm chart create: %s already exists and is not empty; refusing to overwrite an existing chart", directory)
	}

	return nil
}

func ensureHelmChartDirectory(operation string, directory string) error {
	info, err := os.Stat(directory)
	if err != nil {
		return fmt.Errorf("helm chart %s: %s: %w", operation, directory, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("helm chart %s: %s is not a directory", operation, directory)
	}
	return nil
}

func validateHelmChartMetadataValue(kind string, value string) error {
	if value == "" {
		return fmt.Errorf("helm chart package: Chart.yaml %s must not be empty", kind)
	}
	if strings.HasPrefix(value, "-") {
		return fmt.Errorf("helm chart package: Chart.yaml %s %q must not start with '-'", kind, value)
	}
	if strings.ContainsAny(value, "/\\") || strings.IndexByte(value, 0) >= 0 {
		return fmt.Errorf("helm chart package: Chart.yaml %s %q must not contain path separators", kind, value)
	}
	return nil
}

func readHelmChartMetadata(directory string) (helmChartMetadata, error) {
	chartFile := filepath.Join(directory, "Chart.yaml")

	data, err := os.ReadFile(chartFile)
	if err != nil {
		return helmChartMetadata{}, fmt.Errorf("helm chart package: %s: %w", chartFile, err)
	}

	var metadata helmChartMetadata
	if err := yaml.Unmarshal(data, &metadata); err != nil {
		return helmChartMetadata{}, fmt.Errorf("helm chart package: %s: %w", chartFile, err)
	}
	if err := validateHelmChartMetadataValue("name", metadata.Name); err != nil {
		return helmChartMetadata{}, err
	}
	if err := validateHelmChartMetadataValue("version", metadata.Version); err != nil {
		return helmChartMetadata{}, err
	}

	return metadata, nil
}

func CreateHelmChartContext(ctx context.Context, directory string, options HelmChartCreateOptions) error {
	if err := validateHelmChartPath("create", "directory", directory); err != nil {
		return err
	}
	if err := ensureHelmChartCreateTarget(directory); err != nil {
		return err
	}

	args := []string{"create", directory}
	if options.DryRun {
		printHelmDryRun(args)
		return nil
	}

	return runHelm(ctx, "create", args...)
}

func LintHelmChartContext(ctx context.Context, directory string) error {
	if err := validateHelmChartPath("lint", "directory", directory); err != nil {
		return err
	}
	if err := ensureHelmChartDirectory("lint", directory); err != nil {
		return err
	}

	return runHelm(ctx, "lint", "lint", directory)
}

func TemplateHelmChartContext(ctx context.Context, releaseName string, directory string) (string, error) {
	if err := validateHelmChartReleaseName(releaseName); err != nil {
		return "", err
	}
	if err := validateHelmChartPath("template", "directory", directory); err != nil {
		return "", err
	}
	if err := ensureHelmChartDirectory("template", directory); err != nil {
		return "", err
	}

	output, err := runHelmOutput(ctx, "template", "template", releaseName, directory)
	if err != nil {
		return "", err
	}

	return string(output), nil
}

func PackageHelmChartContext(ctx context.Context, directory string, options HelmChartPackageOptions) (string, error) {
	if err := validateHelmChartPath("package", "directory", directory); err != nil {
		return "", err
	}
	if options.Destination != "" {
		if err := validateHelmChartPath("package", "--destination", options.Destination); err != nil {
			return "", err
		}
	}

	metadata, err := readHelmChartMetadata(directory)
	if err != nil {
		return "", err
	}

	destination := cmp.Or(options.Destination, ".")
	archivePath := filepath.Join(destination, metadata.Name+"-"+metadata.Version+".tgz")

	if _, err := os.Lstat(archivePath); err == nil {
		return "", fmt.Errorf("helm chart package: archive %s already exists; refusing to overwrite", archivePath)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("helm chart package: %s: %w", archivePath, err)
	}

	args := []string{"package", directory}
	if options.Destination != "" {
		args = append(args, "--destination", options.Destination)
	}
	if options.DryRun {
		printHelmDryRun(args)
		return archivePath, nil
	}

	if err := runHelm(ctx, "package", args...); err != nil {
		return "", err
	}
	if _, err := os.Lstat(archivePath); err != nil {
		return "", fmt.Errorf("helm chart package: expected archive %s: %w", archivePath, err)
	}

	return archivePath, nil
}
