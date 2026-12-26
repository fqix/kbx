package model

import (
	"os"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// The default node shell images in the Aliyun registry are the copies that
// .github/workflows/sync-images.yml makes of the others, and RelayMirror is
// the one it makes of RelayRepository.
func TestDefaultImagesAreSynced(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/sync-images.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Env  map[string]string `json:"env"`
		Jobs map[string]struct {
			Strategy struct {
				Matrix struct {
					Image []string `json:"image"`
				} `json:"matrix"`
			} `json:"strategy"`
		} `json:"jobs"`
	}
	if err := yaml.Unmarshal(b, &wf); err != nil {
		t.Fatal(err)
	}
	mirror := wf.Env["REGISTRY"] + "/" + wf.Env["NAMESPACE"] + "/"
	var copies, sources []string
	for _, src := range wf.Jobs["sync"].Strategy.Matrix.Image {
		copies = append(copies, mirror+src[strings.LastIndex(src, "/")+1:]) // the last part of the source
		sources = append(sources, src)
	}
	mirrored, upstream := []string{RelayMirror}, []string{RelayRepository}
	for _, img := range DefaultNodeShellImages {
		if strings.HasPrefix(img, mirror) {
			mirrored = append(mirrored, img)
		} else {
			upstream = append(upstream, img)
		}
	}
	slices.Sort(copies)
	slices.Sort(mirrored)
	slices.Sort(sources)
	slices.Sort(upstream)
	if len(copies) == 0 || !slices.Equal(copies, mirrored) || !slices.Equal(sources, upstream) {
		t.Errorf("the workflow copies %v to %v; the defaults are %v and %v", sources, copies, upstream, mirrored)
	}
}
