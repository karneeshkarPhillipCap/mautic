package config

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// TestPHPSourcesUnchanged fails when a PHP file that this package copies by
// hand changes. When it fails: read the PHP diff, port the change to Go,
// regenerate testdata/defaults.golden.json if needed, then update the hash.
func TestPHPSourcesUnchanged(t *testing.T) {
	root := repoRoot(t)
	ported := map[string]string{
		"app/config/paths.php":                                        "bf9604ea7437a61bbbcc4fa9f8a1be63ba97ba3c061062a59ad4cb0a1ec6e03a",
		"app/config/bootstrap.php":                                    "9bfacbf7efa6498279ef1f45d1eb0c2192ae31f176813d7b6ae0f0d30a16d63e",
		"app/config/parameters.php":                                   "449ec5a748a09521773fb90e653f9354f66d0a8bde68779cc81f6ddba7e0e7dd",
		"app/config/security.php":                                     "3231c84f42d75f43df235619a195f26843132983210415f184d6e1033bc56991",
		"app/AppKernel.php":                                           "3f9643e301b3788a1fd595deae05d7dc3c2f6081da02dca82dd405b0965f1439",
		"app/bundles/CoreBundle/Loader/ParameterLoader.php":           "11906844fb59a9f6880f1547f801926d6c7e5a28ddf01c53ad27a2aa3197bcb8",
		"app/bundles/CoreBundle/Loader/EnvVars/ApiEnvVars.php":        "5040c4a1ed4b24944565de8e4fe1e1b654dff35f951c91a15f851de44815f122",
		"app/bundles/CoreBundle/Loader/EnvVars/ConfigEnvVars.php":     "6601d69e9d73817172218525b9779ee5cb24920ae220aeada0f33dcd3e63cedb",
		"app/bundles/CoreBundle/Loader/EnvVars/ElFinderEnvVars.php":   "cd9307e950eafe10e3461ea5b2f76d16c173d9823d5c122cdac2ff193f637de2",
		"app/bundles/CoreBundle/Loader/EnvVars/MigrationsEnvVars.php": "9994b2f49d0eee1caa7f5825bab2cf1127f498f0f52b56bbd30c5087803a3069",
		"app/bundles/CoreBundle/Loader/EnvVars/SAMLEnvVars.php":       "7c27744d91bd18830a91688e3dd3dbeddafb108dbea7856a1354a0f4ce38db96",
		"app/bundles/CoreBundle/Loader/EnvVars/SessionEnvVars.php":    "298ae5803fd25466a2d5857fdebf23cfa1d794b5ede2c430def553fe478ad901",
		"app/bundles/CoreBundle/Loader/EnvVars/SiteUrlEnvVars.php":    "3c6ec1a77260f063647ff4d51f0f3e9609651679f9819a7ba205e9ad75716a9c",
		"app/bundles/CoreBundle/Loader/EnvVars/TwigEnvVars.php":       "b485bef957f6a6449db7c546692db732878e0d2f5eddd5d6d872d43e867bded8",
	}
	for rel, want := range ported {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			continue
		}
		sum := sha256.Sum256(b)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("%s changed (sha256 %s). Port the change to internal/platform/config, then update this hash.", rel, got)
		}
	}
}
