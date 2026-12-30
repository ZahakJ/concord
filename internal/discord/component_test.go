package discord

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestParts(t *testing.T) {
	text := `{"type":10,"content":"hi"}`
	for in, want := range map[string][]Part{
		``:      nil,
		`null`:  nil,
		`"odd"`: nil,
		`[5,{"type":"x"},{"type":99,"content":"later"},{"type":14},` + text + `]`: {{Kind: PartText, Text: "hi"}},
		`[{"type":17,"components":[{"type":9,"components":[` + text + `],"accessory":{"type":2,"style":5,"label":"Go","url":"https://a.example"}}]}]`: {
			{Kind: PartText, Text: "hi"}, {Kind: PartLink, Text: "Go", URL: "https://a.example"}},
		`[{"type":1,"components":[{"type":2,"style":1,"label":"No","custom_id":"x"}]},{"type":13,"file":{"url":"https://a.example/f"}}]`: {
			{Kind: PartPicture, URL: "https://a.example/f"}},
	} {
		if got := Parts(json.RawMessage(in)); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", in, got, want)
		}
	}
	if got := Parts(json.RawMessage("[" + strings.Repeat(text+",", maxParts+5) + text + "]")); len(got) != maxParts {
		t.Errorf("%d parts", len(got))
	}
	deep := strings.Repeat(`{"type":17,"components":[`, 5000) + text + strings.Repeat("]}", 5000)
	if got := Parts(json.RawMessage("[" + deep + "]")); len(got) != 0 {
		t.Errorf("nested past the limit: %+v", got)
	}
}
