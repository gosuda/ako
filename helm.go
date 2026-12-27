package main

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/gosuda/ako/generator/k8s"
	"github.com/gosuda/ako/util/table"
)

func helmCommand() *cli.Command {
	return &cli.Command{
		Name:        "helm",
		Usage:       "Manage Helm repositories, charts and releases",
		Description: "Run Helm repository, chart search and release operations through ako. Requires the helm executable on PATH; ako does not install Helm.\n\nExamples:\n  ako helm repo add bitnami https://charts.bitnami.com/bitnami\n  ako helm search bitnami wordpress\n  ako helm release install --repo-url https://charts.bitnami.com/bitnami --namespace demo mysite wordpress\n  ako helm chart create ./mychart",
		Commands: []*cli.Command{
			helmRepoCommand(),
			helmSearchCommand(),
			helmReleaseCommand(),
			helmChartCommand(),
		},
	}
}

func namespaceFlag() cli.Flag {
	return &cli.StringFlag{
		Name:    "namespace",
		Aliases: []string{"n"},
		Usage:   "Kubernetes namespace",
		Value:   "default",
	}
}

func kubeContextFlag() cli.Flag {
	return &cli.StringFlag{
		Name:    "kube-context",
		Aliases: []string{"context"},
		Usage:   "Kubernetes context passed to helm as --kube-context (empty uses the current context)",
	}
}

func dryRunFlag() cli.Flag {
	return &cli.BoolFlag{Name: "dry-run", Usage: "Validate and print the helm command plan without contacting a cluster or repository or writing state"}
}

func invalidHelmArg(usage string, format string, args ...any) error {
	return fmt.Errorf("usage: %s: %s", usage, fmt.Sprintf(format, args...))
}

func exactHelmArgs(cmd *cli.Command, want int, usage string) ([]string, error) {
	args := cmd.Args().Slice()
	if len(args) != want {
		return nil, fmt.Errorf("usage: %s (want %d argument(s), got %d)", usage, want, len(args))
	}
	return args, nil
}

func validateHelmValueMode(usage string, kind string, value string, allowSlash bool) error {
	if value == "" {
		return invalidHelmArg(usage, "%s must not be empty", kind)
	}
	if strings.HasPrefix(value, "-") {
		return invalidHelmArg(usage, "%s %q must not start with '-'", kind, value)
	}
	if strings.ContainsAny(value, " \t\r\n") {
		return invalidHelmArg(usage, "%s %q must not contain whitespace", kind, value)
	}
	if !allowSlash && strings.Contains(value, "/") {
		return invalidHelmArg(usage, "%s %q must not contain '/'", kind, value)
	}
	return nil
}

func validateHelmValue(usage string, kind string, value string) error {
	return validateHelmValueMode(usage, kind, value, false)
}

func validateHelmPathValue(usage string, kind string, value string) error {
	return validateHelmValueMode(usage, kind, value, true)
}

func validateHelmRepoURL(usage string, raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || strings.ContainsAny(raw, " \t\r\n") || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return invalidHelmArg(usage, "repository URL must be an http(s) URL with a host")
	}
	return nil
}

func helmReleaseOptions(cmd *cli.Command, usage string) (k8s.HelmReleaseOptions, error) {
	options := k8s.HelmReleaseOptions{
		Namespace:   cmd.String("namespace"),
		KubeContext: cmd.String("kube-context"),
	}
	if err := validateHelmValue(usage, "namespace", options.Namespace); err != nil {
		return k8s.HelmReleaseOptions{}, err
	}
	if options.KubeContext != "" {
		if err := validateHelmPathValue(usage, "kube-context", options.KubeContext); err != nil {
			return k8s.HelmReleaseOptions{}, err
		}
	}
	return options, nil
}

func helmRepoCommand() *cli.Command {
	return &cli.Command{
		Name:    "repo",
		Aliases: []string{"r"},
		Usage:   "Manage Helm repositories",
		Commands: []*cli.Command{
			{
				Name:        "list",
				Aliases:     []string{"ls", "l"},
				Usage:       "List Helm repositories",
				Description: "List the Helm repositories configured on this machine.\n\nExample:\n  ako helm repo list",
				Action: func(ctx context.Context, cmd *cli.Command) error {
					if _, err := exactHelmArgs(cmd, 0, "ako helm repo list"); err != nil {
						return err
					}

					repos, err := k8s.ListHelmReposContext(ctx)
					if err != nil {
						return err
					}

					if len(repos) == 0 {
						log.Println("No helm repos found")
						return nil
					}

					repos.Print()
					return nil
				},
			},
			{
				Name:        "add",
				Aliases:     []string{"a"},
				Usage:       "Add a Helm repository",
				ArgsUsage:   "<name> <url>",
				Description: "Add a Helm chart repository under an explicit name.\n\nExample:\n  ako helm repo add bitnami https://charts.bitnami.com/bitnami",
				Flags:       []cli.Flag{dryRunFlag()},
				Action: func(ctx context.Context, cmd *cli.Command) error {
					const usage = "ako helm repo add <name> <url>"

					args, err := exactHelmArgs(cmd, 2, usage)
					if err != nil {
						return err
					}
					if err := validateHelmValue(usage, "repo name", args[0]); err != nil {
						return err
					}
					if err := validateHelmRepoURL(usage, args[1]); err != nil {
						return err
					}

					if err := k8s.AddHelmRepoWithOptionsContext(ctx, args[0], args[1], k8s.HelmRepoOptions{DryRun: cmd.Bool("dry-run")}); err != nil {
						return err
					}

					if !cmd.Bool("dry-run") {
						log.Printf("Added helm repo: %s", args[0])
					}
					return nil
				},
			},
			{
				Name:        "remove",
				Aliases:     []string{"rm", "d"},
				Usage:       "Remove a Helm repository",
				ArgsUsage:   "<name>",
				Description: "Remove a Helm chart repository by name. This does not uninstall releases installed from it.\n\nExample:\n  ako helm repo remove bitnami",
				Flags:       []cli.Flag{dryRunFlag()},
				Action: func(ctx context.Context, cmd *cli.Command) error {
					const usage = "ako helm repo remove <name>"

					args, err := exactHelmArgs(cmd, 1, usage)
					if err != nil {
						return err
					}
					if err := validateHelmValue(usage, "repo name", args[0]); err != nil {
						return err
					}

					if err := k8s.RemoveHelmRepoWithOptionsContext(ctx, args[0], k8s.HelmRepoOptions{DryRun: cmd.Bool("dry-run")}); err != nil {
						return err
					}

					if !cmd.Bool("dry-run") {
						log.Printf("Removed helm repo: %s", args[0])
					}
					return nil
				},
			},
		},
	}
}

func helmSearchCommand() *cli.Command {
	return &cli.Command{
		Name:        "search",
		Aliases:     []string{"s"},
		Usage:       "Search Helm charts in a repository",
		ArgsUsage:   "<repo> <query>",
		Description: "Search for charts matching <query> in the configured Helm repository <repo> and print the results.\n\nExample:\n  ako helm search bitnami wordpress",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			const usage = "ako helm search <repo> <query>"

			args, err := exactHelmArgs(cmd, 2, usage)
			if err != nil {
				return err
			}
			if err := validateHelmPathValue(usage, "repo", args[0]); err != nil {
				return err
			}
			if err := validateHelmPathValue(usage, "query", args[1]); err != nil {
				return err
			}

			charts, err := k8s.SearchHelmChartContext(ctx, args[0], args[1])
			if err != nil {
				return err
			}

			if len(charts) == 0 {
				log.Println("No helm charts found")
				return nil
			}

			charts.Print()
			return nil
		},
	}
}

func helmReleaseCommand() *cli.Command {
	return &cli.Command{
		Name:    "release",
		Aliases: []string{"rel"},
		Usage:   "Manage Helm releases",
		Commands: []*cli.Command{
			{
				Name:        "list",
				Aliases:     []string{"ls", "l"},
				Usage:       "List Helm releases",
				Description: "List Helm releases in a namespace.\n\nExamples:\n  ako helm release list\n  ako helm release list --namespace demo --kube-context kind-test",
				Flags: []cli.Flag{
					namespaceFlag(),
					kubeContextFlag(),
				},
				Action: func(ctx context.Context, cmd *cli.Command) error {
					const usage = "ako helm release list [--namespace <namespace>] [--kube-context <context>]"

					if _, err := exactHelmArgs(cmd, 0, usage); err != nil {
						return err
					}
					options, err := helmReleaseOptions(cmd, usage)
					if err != nil {
						return err
					}

					releases, err := k8s.ListHelmReleasesContext(ctx, options)
					if err != nil {
						return err
					}

					if len(releases) == 0 {
						log.Println("No helm releases found")
						return nil
					}

					tbl := table.NewTableBuilder("NAME", "NAMESPACE", "REVISION", "UPDATED", "STATUS", "CHART", "APP VERSION")
					for _, release := range releases {
						tbl.AppendRow(release.Name, release.Namespace, release.Revision, release.Updated, release.Status, release.Chart, release.AppVersion)
					}
					tbl.Print()
					return nil
				},
			},
			{
				Name:        "install",
				Aliases:     []string{"i"},
				Usage:       "Install a Helm chart as a release",
				ArgsUsage:   "--repo-url <url> <release-name> <chart>",
				Description: "Install <chart> from the repository at --repo-url as release <release-name>. Use ako helm repo list to see configured repository URLs.\n\nExample:\n  ako helm release install --repo-url https://charts.bitnami.com/bitnami --namespace demo mysite wordpress",
				Flags: []cli.Flag{
					namespaceFlag(),
					kubeContextFlag(),
					dryRunFlag(),
					&cli.StringFlag{
						Name:  "repo-url",
						Usage: "Helm chart repository URL",
					},
				},
				Action: func(ctx context.Context, cmd *cli.Command) error {
					const usage = "ako helm release install --repo-url <url> <release-name> <chart> [--namespace <namespace>] [--kube-context <context>] [--dry-run]"

					args, err := exactHelmArgs(cmd, 2, usage)
					if err != nil {
						return err
					}
					if err := validateHelmValue(usage, "release name", args[0]); err != nil {
						return err
					}
					if err := validateHelmPathValue(usage, "chart", args[1]); err != nil {
						return err
					}

					repoURL := cmd.String("repo-url")
					if repoURL == "" {
						return invalidHelmArg(usage, "--repo-url is required")
					}
					if err := validateHelmRepoURL(usage, repoURL); err != nil {
						return err
					}

					options, err := helmReleaseOptions(cmd, usage)
					if err != nil {
						return err
					}
					options.DryRun = cmd.Bool("dry-run")

					repoURL = strings.TrimSuffix(repoURL, "/")
					chart := k8s.HelmSearchItem{URL: repoURL + "/" + strings.TrimPrefix(args[1], "/")}
					chart.Repository.URL = repoURL

					if err := k8s.InstallHelmChartContext(ctx, chart, args[0], options); err != nil {
						return err
					}

					if !cmd.Bool("dry-run") {
						log.Printf("Installed helm release: %s", args[0])
					}
					return nil
				},
			},
			{
				Name:        "uninstall",
				Aliases:     []string{"rm", "d", "remove"},
				Usage:       "Uninstall a Helm release",
				ArgsUsage:   "<release-name>",
				Description: "Uninstall a Helm release by name.\n\nExample:\n  ako helm release uninstall --namespace demo mysite",
				Flags: []cli.Flag{
					namespaceFlag(),
					kubeContextFlag(),
					dryRunFlag(),
				},
				Action: func(ctx context.Context, cmd *cli.Command) error {
					const usage = "ako helm release uninstall <release-name> [--namespace <namespace>] [--kube-context <context>] [--dry-run]"

					args, err := exactHelmArgs(cmd, 1, usage)
					if err != nil {
						return err
					}
					if err := validateHelmValue(usage, "release name", args[0]); err != nil {
						return err
					}

					options, err := helmReleaseOptions(cmd, usage)
					if err != nil {
						return err
					}
					options.DryRun = cmd.Bool("dry-run")

					if err := k8s.UninstallHelmChartContext(ctx, args[0], options); err != nil {
						return err
					}

					if !cmd.Bool("dry-run") {
						log.Printf("Uninstalled helm release: %s", args[0])
					}
					return nil
				},
			},
		},
	}
}
