package schedule

// Concord-added (not part of upstream mls-go): MLS-Exporter against the MLS
// working group's key-schedule vectors. Upstream ran those vectors for every
// secret of an epoch but not for the exporter's output, and its Exporter
// used the label "exporter" where RFC 9420 section 8.5 has "exported".

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/thomas-vilte/mls-go/ciphersuite"
)

func TestExporterMatchesTheInteropVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "testdata", "mls-interop-testvectors", "test-vectors", "key-schedule.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		CipherSuite uint16 `json:"cipher_suite"`
		Epochs      []struct {
			ExporterSecret string `json:"exporter_secret"`
			Exporter       struct {
				Label   string `json:"label"`
				Context string `json:"context"`
				Length  int    `json:"length"`
				Secret  string `json:"secret"`
			} `json:"exporter"`
		} `json:"epochs"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	unhex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	checked := 0
	for _, v := range vectors {
		cs := ciphersuite.CipherSuite(v.CipherSuite)
		if !cs.IsSupported() {
			continue
		}
		for i, e := range v.Epochs {
			got, err := Exporter(ciphersuite.NewSecretForCS(cs, unhex(e.ExporterSecret)), cs,
				ExporterLabel(e.Exporter.Label), unhex(e.Exporter.Context), e.Exporter.Length)
			if err != nil {
				t.Fatal(err)
			}
			if hex.EncodeToString(got) != e.Exporter.Secret {
				t.Errorf("%s epoch %d: exporter\n  got  %x\n  want %s", cs, i, got, e.Exporter.Secret)
			}
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("no vector was checked")
	}
	t.Logf("%d exporter vectors", checked)
}
