package registry

import "github.com/tlmcguire/aisai/internal/pypi"

// NewPublicSet configures the built-in public source registries for AISAI hosts.
func NewPublicSet(python *pypi.Client, userAgent string) (*Set, error) {
	goIndex, err := NewGo(GoOptions{UserAgent: userAgent})
	if err != nil {
		return nil, err
	}
	mavenIndex, err := NewMaven(MavenOptions{UserAgent: userAgent})
	if err != nil {
		return nil, err
	}
	gemIndex, err := NewGem(GemOptions{UserAgent: userAgent})
	if err != nil {
		return nil, err
	}
	nugetIndex, err := NewNuGet(NuGetOptions{UserAgent: userAgent})
	if err != nil {
		return nil, err
	}
	composerIndex, err := NewComposer(ComposerOptions{UserAgent: userAgent})
	if err != nil {
		return nil, err
	}
	return NewSet(
		NewPyPI(python),
		NewNPM(NPMOptions{UserAgent: userAgent}),
		NewCrates(CratesOptions{UserAgent: userAgent + " (+https://github.com/tlmcguire/aisai)"}),
		goIndex,
		mavenIndex,
		composerIndex,
		nugetIndex,
		gemIndex,
	), nil
}
