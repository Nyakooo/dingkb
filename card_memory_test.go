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

func TestAttendanceReminderCard(t *testing.T) {
	payload := []byte(`noise {"title":"打卡提醒","subTitle":"17:30 下班打卡提醒","text":"已经下班21分钟了，不要忘记下班打卡哦","sendTime":"2026-12-11 17:51","CARD_INSTANCE_ID":73,"CARD_MODIFIED_AT":10} tail`)
	found := map[string]cardResult{}
	findCardObjects(payload, map[string]bool{"73": true}, found)
	card := found["73"]
	if !card.Complete || !strings.Contains(card.Text, "**17:30 下班打卡提醒**") || !strings.Contains(card.Text, "已经下班21分钟了") {
		t.Fatalf("unexpected reminder: %+v", card)
	}
	reloaded := map[string]cardResult{}
	findCardObjects([]byte(card.Raw), map[string]bool{"73": true}, reloaded)
	if reloaded["73"] != card {
		t.Fatal("reminder did not survive cache reload")
	}
}

func TestAttendanceResultCard(t *testing.T) {
	payload := []byte(`noise {"cardTitle":"打卡结果","title":"09:14 上班打卡·迟到","contentList":[{"title":"本月累积","text":"迟到8次共383分钟"},{"title":"班次时间","text":"12月11日 08:30上班"},{"title":"打卡方式","text":"地点打卡"},{"title":"打卡地点","text":"光大安石"}],"today":"2026年12月11日","CARD_INSTANCE_ID":73,"CARD_MODIFIED_AT":10} tail`)
	found := map[string]cardResult{}
	findCardObjects(payload, map[string]bool{"73": true}, found)
	card := found["73"]
	for _, value := range []string{"**09:14 上班打卡·迟到**", "本月累积：迟到8次共383分钟", "班次时间：12月11日 08:30上班", "打卡方式：地点打卡", "打卡地点：光大安石", "2026年12月11日"} {
		if !card.Complete || !strings.Contains(card.Text, value) {
			t.Fatalf("missing %q in %+v", value, card)
		}
	}
	reloaded := map[string]cardResult{}
	findCardObjects([]byte(card.Raw), map[string]bool{"73": true}, reloaded)
	if reloaded["73"] != card {
		t.Fatal("result did not survive cache reload")
	}
}

func TestContentCards(t *testing.T) {
	for _, tc := range []struct {
		raw      string
		parts    []string
		complete bool
	}{
		{`{"config":{"title":"安全提醒","titleDescription":"2026-12-06"},"content":"安全提醒：新设备登录。\n- 登录方式：扫码登录","CARD_INSTANCE_ID":1,"CARD_MODIFIED_AT":2}`, []string{"安全提醒", "2026-12-06", "登录方式：扫码登录"}, true},
		{`{"loginDevice":"ubuntu","loginMethod":"扫码登录","loginTime":"2026-12-06 10:12","CARD_INSTANCE_ID":1,"CARD_MODIFIED_AT":2}`, []string{"登录设备：ubuntu", "登录方式：扫码登录"}, true},
		{`{"title":"通知","summary":"摘要内容","CARD_INSTANCE_ID":1,"CARD_MODIFIED_AT":2}`, []string{"通知", "摘要内容"}, false},
	} {
		found := map[string]cardResult{}
		findCardObjects([]byte(tc.raw), map[string]bool{"1": true}, found)
		card := found["1"]
		if card.Complete != tc.complete {
			t.Fatalf("unexpected completeness: %+v", card)
		}
		for _, part := range tc.parts {
			if !strings.Contains(card.Text, part) {
				t.Fatalf("missing %q: %+v", part, card)
			}
		}
		reloaded := map[string]cardResult{}
		findCardObjects([]byte(card.Raw), map[string]bool{"1": true}, reloaded)
		if reloaded["1"] != card {
			t.Fatalf("cache mismatch: %+v %+v", card, reloaded["1"])
		}
	}
}

func TestMeetingCard(t *testing.T) {
	raw := `{"CARD_INSTANCE_ID":12,"CARD_MODIFIED_AT":3,"title":"项目会议","startTime":1796891637000,"durationMicros":"00:08:48","nonOperatorNick":"李四","smartSummaryContent":"会议讨论了发布流程"}`
	found := map[string]cardResult{}
	findCardObjects([]byte(raw), map[string]bool{"12": true}, found)
	card := found["12"]
	for _, value := range []string{"项目会议", "时长 00:08:48", "所有者：李四", "会议讨论了发布流程"} {
		if !card.Complete || !strings.Contains(card.Text, value) {
			t.Fatalf("missing %q in %+v", value, card)
		}
	}
	reloaded := map[string]cardResult{}
	findCardObjects([]byte(card.Raw), map[string]bool{"12": true}, reloaded)
	if reloaded["12"] != card {
		t.Fatal("meeting card cache mismatch")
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

func TestGenericCardFallback(t *testing.T) {
	// 未知模板卡片：仅当同时具备标题与正文/键值列表时才兜底收录，避免空壳 JSON 写入 card_cache。
	raw := []byte(
		`{"CARD_INSTANCE_ID":101,"CARD_MODIFIED_AT":10,"cardTitle":"审批通知","contentList":[{"title":"申请人","text":"张三"},{"title":"状态","text":"已通过"}]}` +
			`{"CARD_INSTANCE_ID":102,"CARD_MODIFIED_AT":10,"title":"仅标题无正文"}`,
	)
	out := map[string]cardResult{}
	findCardObjects(raw, map[string]bool{"101": true, "102": true}, out)
	got, ok := out["101"]
	if !ok || !strings.Contains(got.Text, "审批通知") || !strings.Contains(got.Text, "申请人：张三") || !strings.Contains(got.Text, "状态：已通过") {
		t.Fatalf("通用卡片兜底提取异常: %+v", out)
	}
	if _, exists := out["102"]; exists {
		t.Fatalf("缺少正文与列表的空壳卡片不应被收录: %+v", out["102"])
	}
}
