package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/google/go-containerregistry/pkg/crane"
	"github.com/spf13/cobra"
)

type (
	publication struct {
		registry    registry
		fingerprint string
		tags        []string
		arguments   []string
	}
)

func publishCommand() *cobra.Command {
	var force bool

	command := &cobra.Command{
		Use:   "publish",
		Short: "Tag the pushed amd64 and arm64 digests of every built line as multi-platform images",
		Args:  cobra.NoArgs,
		RunE:  func(command *cobra.Command, _ []string) error { return publish(command.Context(), force) },
	}
	command.Flags().BoolVar(&force, "force", false, "tag every image without checking the published fingerprints")

	return command
}

func publish(ctx context.Context, force bool) error {
	sources, err := readSources()
	if err != nil {
		return err
	}

	pushed, err := readPushed()
	if err != nil {
		return err
	}

	slots := map[string]chan struct{}{}
	for _, registry := range registries {
		if err := registry.login(); err != nil {
			return err
		}

		slots[registry.image] = make(chan struct{}, registry.parallelism)
	}

	baseDigests, err := fetchBaseDigests(ctx, sortedKeys(sources.basePins))
	if err != nil {
		return err
	}

	creations, err := planManifests(pushed, sources.lines, sources.basePins, lineFingerprints(sources, baseDigests))
	if err != nil {
		return err
	}

	errs := make([]error, len(creations))

	var group sync.WaitGroup
	for index, creation := range creations {
		group.Go(func() {
			slots[creation.registry.image] <- struct{}{}
			defer func() { <-slots[creation.registry.image] }()

			if !force && published(ctx, creation) {
				_, _ = fmt.Fprintf(os.Stderr, "%s is already published\n", creation.tags[0])

				return
			}

			errs[index] = retryRateLimited(func() *exec.Cmd { return command("docker", creation.arguments...) })
		})
	}
	group.Wait()

	return errors.Join(errs...)
}

func published(ctx context.Context, creation publication) bool {
	fingerprint, err := publishedFingerprint(ctx, creation.tags[0])
	if err != nil || fingerprint != creation.fingerprint {
		return false
	}

	expected, err := crane.Digest(creation.tags[0], crane.WithContext(ctx))
	if err != nil {
		return false
	}

	for _, tag := range creation.tags[1:] {
		if digest, err := crane.Digest(tag, crane.WithContext(ctx)); err != nil || digest != expected {
			return false
		}
	}

	return true
}

func readPushed() (map[string]configuration, error) {
	files, err := filepath.Glob(filepath.Join(digestsDirectory, "*.json"))
	if err != nil {
		return nil, err
	}

	pushed := map[string]configuration{}
	for _, file := range files {
		line, architecture, _ := strings.Cut(strings.TrimSuffix(filepath.Base(file), ".json"), "-")

		value, err := readConfiguration(file)
		if err != nil {
			return nil, err
		}

		if pushed[architecture] == nil {
			pushed[architecture] = configuration{}
		}

		for variant, digest := range value[line] {
			pushed[architecture].set(line, variant, digest)
		}
	}

	return pushed, nil
}

func planManifests(pushed map[string]configuration, lines, basePins, fingerprints configuration) ([]publication, error) {
	built := map[string]bool{}
	for _, architecture := range architectures {
		for line := range pushed[architecture] {
			built[line] = true
		}
	}

	if len(built) == 0 {
		return nil, fmt.Errorf("no pushed digests found in %s", digestsDirectory)
	}

	var creations []publication
	for _, line := range sortedKeys(built) {
		builds, err := planBuilds(line, lines, basePins)
		if err != nil {
			return nil, err
		}

		for _, build := range builds {
			fingerprint := fingerprints[line][build.variant]
			if fingerprint == "" {
				return nil, fmt.Errorf("no fingerprint for %s", build.target())
			}

			var sources []string
			for _, architecture := range architectures {
				digest := pushed[architecture][line][build.variant]
				if digest == "" {
					return nil, fmt.Errorf("no pushed %s digest for %s", architecture, build.target())
				}

				sources = append(sources, digest)
			}

			for _, registry := range registries {
				creation := publication{registry: registry, fingerprint: fingerprint, tags: build.tags(registry)}
				creation.arguments = []string{"buildx", "imagetools", "create", "--annotation", "index:" + lineAnnotation + "=" + fingerprint}
				for _, tag := range creation.tags {
					creation.arguments = append(creation.arguments, "--tag", tag)
				}

				for _, source := range sources {
					creation.arguments = append(creation.arguments, registries[0].image+"@"+source)
				}

				creations = append(creations, creation)
			}
		}
	}

	return creations, nil
}
