package engine

// TectonicVersion is the pinned Tectonic release installed into <appdata>/engine.
const TectonicVersion = "0.17.0"

// asset is one pinned release archive. SHA256 and Size match the values GitHub publishes
// for the release and were checked against a download.
type asset struct {
	URL    string
	SHA256 string
	Size   int64
	// Zip is true for .zip archives, false for .tar.gz.
	Zip bool
}

const releaseBase = "https://github.com/tectonic-typesetting/tectonic/releases/download/tectonic%400.17.0/"

// tectonicAssets is keyed by GOOS/GOARCH. linux/amd64 is the static musl build, used by the
// container tests.
var tectonicAssets = map[string]asset{
	"darwin/arm64": {
		URL:    releaseBase + "tectonic-0.17.0-aarch64-apple-darwin.tar.gz",
		SHA256: "a3f1cac7c5678f01661a92212f58480ae3b0634115d880dbc59e2953ded45667",
		Size:   21704674,
	},
	"darwin/amd64": {
		URL:    releaseBase + "tectonic-0.17.0-x86_64-apple-darwin.tar.gz",
		SHA256: "7c90ef5b6ddb1eb1937e4337add5237b79338e4b9676459fa91187d24d6cdf80",
		Size:   21790177,
	},
	"windows/amd64": {
		URL:    releaseBase + "tectonic-0.17.0-x86_64-pc-windows-msvc.zip",
		SHA256: "f61ce51f0b0ade1015b7de7ef368541c5424e9756ecbd0d7af97d6d48030845f",
		Size:   21060223,
		Zip:    true,
	},
	"linux/amd64": {
		URL:    releaseBase + "tectonic-0.17.0-x86_64-unknown-linux-musl.tar.gz",
		SHA256: "8533d07f9ccbd7a65824b9e0459041bca34af1eb33daba48f59215593753a3b7",
		Size:   10151914,
	},
}
