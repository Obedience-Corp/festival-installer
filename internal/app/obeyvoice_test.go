package app

import (
	"path/filepath"
	"testing"
)

func TestObeyVoiceDestinationKeepsLoaderLayout(t *testing.T) {
	bin := filepath.Join(string(filepath.Separator)+"managed", "bin")
	program := executableName(obeyVoiceBinary)
	notices := filepath.Join("libexec", obeyVoiceBinary)
	for member, want := range map[string]string{
		program:           program,
		"onnxruntime.dll": "onnxruntime.dll",
		filepath.Join("lib", "libonnxruntime.so"): filepath.Join("lib", "libonnxruntime.so"),
		"manifest.json": filepath.Join(notices, "manifest.json"),
		"LICENSE":       filepath.Join(notices, "LICENSE"),
		filepath.Join("licenses", "sherpa-onnx-LICENSE"): filepath.Join(notices, "licenses", "sherpa-onnx-LICENSE"),
		filepath.Join("licenses", "not-a-library.dll"):   filepath.Join(notices, "licenses", "not-a-library.dll"),
	} {
		got := obeyVoiceDestination(bin, member)
		if got != filepath.Join(bin, want) {
			t.Errorf("%s placed at %s, want %s", member, got, filepath.Join(bin, want))
		}
		if filepath.Dir(got) != bin && !isObeyVoicePayloadPath(got, bin) {
			t.Errorf("uninstall would refuse %s", got)
		}
	}
	for _, path := range []string{
		filepath.Join(bin, "libexec", "obey", "helper"),
		filepath.Join(bin, "..", "lib", "x"),
		filepath.Join(bin, "lib", "deeper", "x"),
	} {
		if isObeyVoicePayloadPath(path, bin) {
			t.Errorf("uninstall would accept %s", path)
		}
	}
}

func TestObeyVoiceTargets(t *testing.T) {
	for target, want := range map[string]bool{
		"obey-voice": true, ObeyVoicePackageID: true, "obey": false, "someone/obey-voice": false,
	} {
		if IsObeyVoiceTarget(target) != want {
			t.Errorf("IsObeyVoiceTarget(%q) = %v", target, !want)
		}
	}
}
