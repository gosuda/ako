package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/gosuda/ako/generator/k8s"
)

func validateHelmDirectoryArg(usage string, kind string, value string) error {
	if value == "" {
		return invalidHelmArg(usage, "%s must not be empty", kind)
	}
	if strings.HasPrefix(value, "-") {
		return invalidHelmArg(usage, "%s %q must not start with '-'", kind, value)
	}
	if strings.IndexByte(value, 0) >= 0 {
		return invalidHelmArg(usage, "%s must not contain NUL", kind)
	}
	return nil
}

type helmChartFlags struct {
	positionals    []string
	destination    string
	destinationSet bool
	dryRun         bool
}

func extractHelmChartFlags(usage string, args []string) (helmChartFlags, error) {
	flags := helmChartFlags{positionals: []string{}}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			flags.positionals = append(flags.positionals, args[i+1:]...)
			break
		}
		if arg == "--dry-run" {
			flags.dryRun = true
			continue
		}
		if arg == "--destination" {
			if flags.destinationSet {
				return helmChartFlags{}, invalidHelmArg(usage, "--destination was given more than once")
			}
			if i+1 >= len(args) {
				return helmChartFlags{}, invalidHelmArg(usage, "--destination requires a value")
			}
			i++
			flags.destination = args[i]
			flags.destinationSet = true
			continue
		}
		if strings.HasPrefix(arg, "--destination=") {
			if flags.destinationSet {
				return helmChartFlags{}, invalidHelmArg(usage, "--destination was given more than once")
			}
			flags.destination = strings.TrimPrefix(arg, "--destination=")
			flags.destinationSet = true
			continue
		}
		flags.positionals = append(flags.positionals, arg)
	}

	return flags, nil
}

func helmChartCommand() *cli.Command {
	return &cli.Command{
		Name:        "chart",
		Usage:       "Create, lint, template and package local Helm charts",
		Description: "Work with local Helm chart directories without contacting a cluster or repository.\n\nExamples:\n  ako helm chart create ./mychart\n  ako helm chart lint ./mychart\n  ako helm chart template mysite ./mychart\n  ako helm chart package ./mychart --destination ./dist",
		Action: func(_ context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() == 0 {
				return cli.ShowSubcommandHelp(cmd)
			}
			return invalidHelmArg("ako helm chart <create|lint|template|package>", "unknown command %q", cmd.Args().First())
		},
		Commands: []*cli.Command{
			{
				Name:        "create",
				Usage:       "Create a new Helm chart",
				ArgsUsage:   "<directory>",
				Description: "Create a new Helm chart in <directory>. Refuses a path that already exists as a file or as a nonempty directory.\n\nExample:\n  ako helm chart create ./mychart",
				Flags:       []cli.Flag{dryRunFlag()},
				Action: func(ctx context.Context, cmd *cli.Command) error {
					const usage = "ako helm chart create <directory> [--dry-run]"

					flags, err := extractHelmChartFlags(usage, cmd.Args().Slice())
					if err != nil {
						return err
					}
					if flags.destinationSet {
						return invalidHelmArg(usage, "--destination is not allowed for create")
					}
					if len(flags.positionals) != 1 {
						return fmt.Errorf("usage: %s (want 1 argument(s), got %d)", usage, len(flags.positionals))
					}
					directory := flags.positionals[0]
					if err := validateHelmDirectoryArg(usage, "directory", directory); err != nil {
						return err
					}

					dryRun := cmd.Bool("dry-run") || flags.dryRun
					if err := k8s.CreateHelmChartContext(ctx, directory, k8s.HelmChartCreateOptions{DryRun: dryRun}); err != nil {
						return err
					}

					if !dryRun {
						log.Printf("Created helm chart: %s", directory)
					}
					return nil
				},
			},
			{
				Name:        "lint",
				Usage:       "Lint a local Helm chart",
				ArgsUsage:   "<directory>",
				Description: "Lint the Helm chart in <directory> and print the helm lint findings.\n\nExample:\n  ako helm chart lint ./mychart",
				Action: func(ctx context.Context, cmd *cli.Command) error {
					const usage = "ako helm chart lint <directory>"

					args, err := exactHelmArgs(cmd, 1, usage)
					if err != nil {
						return err
					}
					if err := validateHelmDirectoryArg(usage, "directory", args[0]); err != nil {
						return err
					}

					return k8s.LintHelmChartContext(ctx, args[0])
				},
			},
			{
				Name:        "template",
				Usage:       "Render a local Helm chart",
				ArgsUsage:   "<release-name> <directory>",
				Description: "Render the Helm chart in <directory> for release <release-name> and print the manifests. Nothing is deployed.\n\nExample:\n  ako helm chart template mysite ./mychart",
				Action: func(ctx context.Context, cmd *cli.Command) error {
					const usage = "ako helm chart template <release-name> <directory>"

					args, err := exactHelmArgs(cmd, 2, usage)
					if err != nil {
						return err
					}
					if err := validateHelmValue(usage, "release name", args[0]); err != nil {
						return err
					}
					if err := validateHelmDirectoryArg(usage, "directory", args[1]); err != nil {
						return err
					}

					output, err := k8s.TemplateHelmChartContext(ctx, args[0], args[1])
					if err != nil {
						return err
					}

					fmt.Print(output)
					return nil
				},
			},
			{
				Name:        "package",
				Usage:       "Package a local Helm chart",
				ArgsUsage:   "<directory>",
				Description: "Package the Helm chart in <directory> into a .tgz archive. Use --destination for the output directory (default: current directory). Refuses to replace an existing archive.\n\nExample:\n  ako helm chart package ./mychart --destination ./dist",
				Flags: []cli.Flag{
					dryRunFlag(),
					&cli.StringFlag{
						Name:  "destination",
						Usage: "Output directory for the packaged chart archive",
					},
				},
				Action: func(ctx context.Context, cmd *cli.Command) error {
					const usage = "ako helm chart package <directory> [--destination <directory>] [--dry-run]"

					flags, err := extractHelmChartFlags(usage, cmd.Args().Slice())
					if err != nil {
						return err
					}
					if len(flags.positionals) != 1 {
						return fmt.Errorf("usage: %s (want 1 argument(s), got %d)", usage, len(flags.positionals))
					}
					directory := flags.positionals[0]
					if err := validateHelmDirectoryArg(usage, "directory", directory); err != nil {
						return err
					}

					destination := ""
					destinationSet := false
					if cmd.IsSet("destination") {
						destination = cmd.String("destination")
						destinationSet = true
					}
					if flags.destinationSet {
						if destinationSet {
							return invalidHelmArg(usage, "--destination was given more than once")
						}
						destination = flags.destination
						destinationSet = true
					}
					if destinationSet {
						if err := validateHelmDirectoryArg(usage, "--destination", destination); err != nil {
							return err
						}
					}

					dryRun := cmd.Bool("dry-run") || flags.dryRun
					archive, err := k8s.PackageHelmChartContext(ctx, directory, k8s.HelmChartPackageOptions{Destination: destination, DryRun: dryRun})
					if err != nil {
						return err
					}

					if !dryRun {
						log.Printf("Packaged helm chart: %s", archive)
					}
					return nil
				},
			},
		},
	}
}
