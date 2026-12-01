package main

import (
	"context"
	"fmt"

	"github.com/panascais-docker/toolkit"
	"github.com/spf13/cobra"
)

func publishCommand() *cobra.Command {
	var force bool

	command := &cobra.Command{
		Use:   "publish",
		Short: "Tag the pushed amd64 and arm64 digests of every built line as multi-platform images on GHCR",
		Args:  cobra.NoArgs,
		RunE:  func(command *cobra.Command, _ []string) error { return publish(command.Context(), force) },
	}
	command.Flags().BoolVar(&force, "force", false, "tag every image without checking the published fingerprints")

	return command
}

func mirrorCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "mirror",
		Short: "Copy the published images of every line from GHCR to Docker Hub and Quay by digest",
		Args:  cobra.NoArgs,
		RunE:  func(command *cobra.Command, _ []string) error { return mirror(command.Context()) },
	}
}

func publish(ctx context.Context, force bool) error {
	sources, err := readSources()
	if err != nil {
		return err
	}

	pushed, err := toolkit.ReadDigests(digestsDirectory)
	if err != nil {
		return err
	}

	if err := registries[0].Login(); err != nil {
		return err
	}

	baseDigests, err := fetchBaseDigests(ctx, toolkit.SortedKeys(sources.basePins))
	if err != nil {
		return err
	}

	publications, err := planManifests(pushed, sources.lines, sources.basePins, lineFingerprints(sources, baseDigests))
	if err != nil {
		return err
	}

	return toolkit.Publish(ctx, registries[0], fingerprintAnnotation, publications, force)
}

func mirror(ctx context.Context) error {
	sources, err := readSources()
	if err != nil {
		return err
	}

	var publications []toolkit.Publication
	for _, line := range toolkit.SortedKeys(sources.lines) {
		builds, err := planBuilds(line, sources.lines, sources.basePins)
		if err != nil {
			return err
		}

		for _, build := range builds {
			publications = append(publications, toolkit.Publication{Names: build.names})
		}
	}

	for _, registry := range registries {
		if err := registry.Login(); err != nil {
			return err
		}
	}

	return toolkit.Mirror(ctx, registries[0], registries[1:], publications)
}

func planManifests(pushed map[string]toolkit.Configuration, lines, basePins, fingerprints configuration) ([]toolkit.Publication, error) {
	targets := map[string]build{}
	for line := range lines {
		builds, err := planBuilds(line, lines, basePins)
		if err != nil {
			return nil, err
		}

		for _, build := range builds {
			targets[build.target()] = build
		}
	}

	built := map[string]bool{}
	for _, architecture := range architectures {
		for target := range pushed[architecture] {
			built[target] = true
		}
	}

	if len(built) == 0 {
		return nil, fmt.Errorf("no pushed digests found in %s", digestsDirectory)
	}

	var publications []toolkit.Publication
	for _, target := range toolkit.SortedKeys(built) {
		build, found := targets[target]
		if !found {
			return nil, fmt.Errorf("no line builds the pushed target %s", target)
		}

		fingerprint := fingerprints[build.line][build.variant]
		if fingerprint == "" {
			return nil, fmt.Errorf("no fingerprint for %s", target)
		}

		var manifests []string
		for _, architecture := range architectures {
			digest := pushed[architecture][target]
			if digest == "" {
				return nil, fmt.Errorf("no pushed %s digest for %s", architecture, target)
			}

			manifests = append(manifests, digest)
		}

		publications = append(publications, toolkit.Publication{Fingerprint: fingerprint, Names: build.names, Manifests: manifests})
	}

	return publications, nil
}
