package main

import (
	"encoding/json"
	"testing"
)

func TestReactionJSON(t *testing.T) {
	ext := `{"interaction":"{\"emotionCount\":2,\"sampleEmotions\":[{\"count\":2,\"emotionTypeV2\":1,\"name\":\"OK\",\"uids\":[101,102]}]}"}`
	out := reactionJSON(ext, map[string]string{"101": "张三", "102": "张三"})
	var rs []storedReaction
	if e := json.Unmarshal([]byte(out), &rs); e != nil {
		t.Fatal(e)
	}
	if len(rs) != 1 || rs[0].Name != "OK" || rs[0].Count != 2 || len(rs[0].Users) != 1 || rs[0].Users[0] != "张三" {
		t.Fatalf("解析结果不符: %s", out)
	}
}

func TestReactionJSONResolvesLargeUID(t *testing.T) {
	ext := `{"interaction":"{\"sampleEmotions\":[{\"count\":1,\"emotionTypeV2\":1,\"name\":\"OK\",\"uids\":[100000001]}]}"}`
	out := reactionJSON(ext, map[string]string{"100000001": "张三"})
	var rs []storedReaction
	if e := json.Unmarshal([]byte(out), &rs); e != nil {
		t.Fatal(e)
	}
	if len(rs) != 1 || len(rs[0].Users) != 1 || rs[0].Users[0] != "张三" {
		t.Fatalf("大 UID 未解析出人名: %s", out)
	}
}

func TestReactionJSONRejectsEmpty(t *testing.T) {
	for _, in := range []string{
		"",
		"not json",
		`{"interaction":""}`,
		`{"interaction":"{}"}`,
		`{"interaction":"{\"sampleEmotions\":[{\"name\":\"\",\"count\":1}]}"}`,
		`{"interaction":"{\"sampleEmotions\":[{\"name\":\"OK\",\"count\":0}]}"}`,
	} {
		if got := reactionJSON(in, nil); got != "" {
			t.Fatalf("不应产生结果 %q: %s", in, got)
		}
	}
}
