package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestLoadedCardParsing(t *testing.T) {
	raw := `{"attachments":[{"extension":"{\"cardInstanceId\":\"123\"}"}]}`
	if id := cardInstanceID(raw); id != "123" {
		t.Fatalf("card ID = %q", id)
	}
	payload := []byte(`noise {"sourceUrl":"dingtalk://test","CARD_INSTANCE_ID":123,"dataContent":{"items":[{"type":"text","data":{"text":"报告"}},{"type":"paragraphSpace","data":{}},{"type":"table","data":{"head":[{"content":[{"content":[{"type":"text","data":{"text":"标题"}}]}]}],"body":[{"content":[{"content":[{"type":"text","data":{"text":"内容"}}]}]}]}}]}} tail`)
	out := map[string]string{}
	findLoadedCards(payload, map[string]bool{"123": true}, out)
	if got := out["123"]; !strings.Contains(got, "报告") || !strings.Contains(got, "| 标题 |") || !strings.Contains(got, "| 内容 |") {
		t.Fatalf("unexpected card: %q", got)
	}
	other := map[string]string{}
	findLoadedCards(payload, map[string]bool{"124": true}, other)
	if len(other) != 0 {
		t.Fatal("matched a different card")
	}
	truncated := map[string]string{}
	findLoadedCards(payload[:len(payload)-30], map[string]bool{"123": true}, truncated)
	if len(truncated) != 0 {
		t.Fatal("accepted partial card")
	}
}

func TestCalendarCommentCard(t *testing.T) {
	payload := []byte(`noise {"title":"普通摘要","desc":"普通正文","CARD_INSTANCE_ID":74} {"assistSend":"1","desc":"会议推迟15分钟","calendarId":"42","CARD_INSTANCE_ID":73,"CARD_MODIFIED_AT":10,"title":"有人评论了日程","jumpUrl":"dingtalk://test"} tail`)
	found := map[string]cardResult{}
	findCardObjects(payload, map[string]bool{"73": true, "74": true}, found)
	card := found["73"]
	if !card.Complete || card.Modified != 10 || card.Text != "有人评论了日程\n\n会议推迟15分钟" {
		t.Fatalf("unexpected calendar card: %+v", card)
	}
	if len(found) != 1 || strings.Contains(card.Raw, "jumpUrl") {
		t.Fatal("unexpected card or action data in the cache")
	}
	reloaded := map[string]cardResult{}
	findCardObjects([]byte(card.Raw), map[string]bool{"73": true}, reloaded)
	if reloaded["73"] != card {
		t.Fatal("calendar card did not survive cache reload")
	}
}

func TestLoadedCardsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := loadedCardTexts(ctx, []item{{kind: 2950, raw: `{"attachments":[{"extension":{"cardInstanceId":"123"}}]}`}}); len(got) != 0 {
		t.Fatal(got)
	}
}
func TestPreserveLoadedCardOnlyForSameInstance(t *testing.T) {
	raw := `{"attachments":[{"extension":{"cardInstanceId":"123"}}]}`
	items := []item{{key: "same", kind: 2950, raw: raw, text: "[钉钉工作通知]"}, {key: "different", kind: 2950, raw: raw, text: "[卡片消息]"}, {key: "new", kind: 2950, raw: raw, text: "新正文"}}
	known := map[string]storedMessageState{"same": {body: "已恢复正文", cardID: "123"}, "different": {body: "旧卡片", cardID: "456"}, "new": {body: "旧正文", cardID: "123"}}
	preserveLoadedCards(items, known)
	if items[0].text != "已恢复正文" || items[1].text != "[卡片消息]" || items[2].text != "新正文" {
		t.Fatalf("unexpected results: %+v", items)
	}
}
func TestCardLink(t *testing.T) {
	var nodes []cardNode
	if err := json.Unmarshal([]byte(`[{"type":"link","data":{"text":"BUG-1","url":"https://example.com/BUG-1"}}]`), &nodes); err != nil {
		t.Fatal(err)
	}
	if got := cardText(nodes); got != "[BUG-1](https://example.com/BUG-1)" {
		t.Fatal(got)
	}
}
func TestCardVersionsAndPartial(t *testing.T) {
	found := map[string]cardResult{}
	p := []byte(`{"CARD_INSTANCE_ID":7,"CARD_MODIFIED_AT":20,"dataContent":{"items":[{"type":"text","data":{"text":"新版本"}},{"type":"newWidget","data":{"text":"未知"}}]}} { "dataContent":{"items":[{"type":"text","data":{"text":"旧版本"}}]},"CARD_INSTANCE_ID":7,"CARD_MODIFIED_AT":10}`)
	findCardObjects(p, map[string]bool{"7": true}, found)
	if c := found["7"]; c.Modified != 20 || c.Complete || c.Text != "新版本" || !strings.Contains(c.Raw, "newWidget") {
		t.Fatalf("unexpected card: %+v", c)
	}
}
func TestCachedCardReparse(t *testing.T) {
	db, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	raw := `{"CARD_INSTANCE_ID":7,"CARD_MODIFIED_AT":10,"dataContent":{"items":[{"type":"text","data":{"text":"缓存正文"}}]}}`
	if _, err = db.Exec(`INSERT INTO card_cache(card_id,raw,modified,complete) VALUES('7',?,10,1)`, raw); err != nil {
		t.Fatal(err)
	}
	cards, err := loadCachedCards(db)
	if err != nil || cards["7"].Text != "缓存正文" || !cards["7"].Complete {
		t.Fatalf("cache: %+v %v", cards, err)
	}
}
func TestCardFieldOrder(t *testing.T) {
	payload := []byte(`{"other":"x","dataContent":{"items":[{"type":"text","data":{"text":"乱序"}}]},"CARD_MODIFIED_AT":3,"CARD_INSTANCE_ID":7}`)
	found := map[string]cardResult{}
	findCardObjects(payload, map[string]bool{"7": true}, found)
	if found["7"].Text != "乱序" {
		t.Fatalf("field order: %+v", found)
	}
}
func TestCardOrderedList(t *testing.T) {
	var nodes []cardNode
	if err := json.Unmarshal([]byte(`[{"type":"orderedList","data":{"items":[{"content":[{"type":"text","data":{"text":"一"}}]},{"content":[{"type":"text","data":{"text":"二"}}]}]}}]`), &nodes); err != nil {
		t.Fatal(err)
	}
	if got := cardText(nodes); got != "1. 一\n2. 二" {
		t.Fatal(got)
	}
}
func TestUnknownOnlyCardIsPreserved(t *testing.T) {
	raw := []byte(`{"CARD_INSTANCE_ID":7,"dataContent":{"items":[{"type":"image","data":{"url":"https://example.com/a"}}]}}`)
	cards := map[string]cardResult{}
	findCardObjects(raw, map[string]bool{"7": true}, cards)
	if c, ok := cards["7"]; !ok || c.Complete || c.Raw == "" {
		t.Fatalf("missing partial card: %+v", cards)
	}
}
func TestCachedPartialRetainsCompleteSource(t *testing.T) {
	db, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	good := `{"CARD_INSTANCE_ID":7,"CARD_MODIFIED_AT":1,"dataContent":{"items":[{"type":"text","data":{"text":"完整"}}]}}`
	partial := `{"CARD_INSTANCE_ID":7,"CARD_MODIFIED_AT":2,"dataContent":{"items":[{"type":"image","data":{}}]}}`
	if _, err = db.Exec(`INSERT INTO card_cache(card_id,raw,modified,complete,complete_raw) VALUES('7',?,2,0,?)`, partial, good); err != nil {
		t.Fatal(err)
	}
	cards, err := loadCachedCards(db)
	if err != nil || cards["7"].Complete || cards["7"].PreviousComplete != "完整" {
		t.Fatalf("partial cache: %+v %v", cards, err)
	}
}
