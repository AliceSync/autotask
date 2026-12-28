package entries

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"

	"autotask/internal/jsondata"
	"autotask/internal/plan"
)

const base = "https://example.invalid/news/feed"

var feed = plan.Processor{Type: "feed"}
var list = plan.Processor{Type: "json-list", Items: "/nested/t~1est/~0", ID: "/id", Title: "/meta/0/title", URL: "/link", Published: "/time", Summary: "/desc"}
var inbox = plan.Output{Type: "inbox"}

const rss = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel>
<title>源</title><link>https://example.invalid</link>
<item><title>ONE &amp; two</title><guid>7</guid><link>one?a=2&amp;b=3#here</link><pubDate>yesterday</pubDate><description><![CDATA[<img src="https://third.invalid/a">更新 <b>系统</b>]]></description><enclosure url="/file.mp3"/></item>
<item><title>ONE 重复</title><guid>7</guid></item>
<item><title>ONE 广告</title><link>javascript:foo</link></item>
<item><title>最后</title><content:encoded>更新 &lt;em&gt;发布&lt;/em&gt;</content:encoded></item>
</channel></rss>`
const atom = `<feed xmlns="http://www.w3.org/2005/Atom" xml:base="https://example.invalid/forum/">
<entry xml:base="topic/"><id>142</id><title>Alpha <b>项目</b></title><link rel="self" href="secret"/><link href="./v"/><link rel="enclosure" href="../v.zip"/><content type="xhtml"><div><a href="https://x.invalid/">介绍</a><p>详情</p></div></content><published>2026</published><updated>2027</updated></entry>
</feed>`
const jf = `{"version":"https://jsonfeed.org/version/1.1","items":[{"id":"42","title":"标题","url":"/story","attachments":[{"url":"file"}],"content_html":"<b>Good</b>","date_published":"today"},{"id":"29","content_text":"仅正文","external_url":"https://name:secret@host.invalid/"}]}`
const jl = `{"nested":{"t/est":{"~":[{"id":999999999999999999,"meta":[{"title":"Release"}],"link":"one","time":123,"desc":"ok"},{"id":999999999999999998,"meta":[{"title":true}],"link":"data:secret"}]}}}`

func TestFormats(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		p     plan.Processor
		fmt   string
		n     int
		first Item
	}{
		{rss, feed, "RSS", 3, Item{Title: "ONE & two", URL: "https://example.invalid/news/one?a=2&b=3", Summary: "更新 系统", Attachment: "https://example.invalid/file.mp3", Published: "yesterday"}},
		{atom, feed, "Atom", 1, Item{Title: "Alpha 项目", URL: "https://example.invalid/forum/topic/v", Attachment: "https://example.invalid/forum/v.zip", Summary: "介绍 详情", Published: "2026"}},
		{jf, feed, "JSON Feed", 2, Item{Title: "标题", URL: "https://example.invalid/story", Attachment: "https://example.invalid/news/file", Summary: "Good", Published: "today"}},
		{jl, list, "JSON 列表", 2, Item{Title: "Release", URL: "https://example.invalid/news/one", Published: "123", Summary: "ok"}},
		{`<rdf:RDF xmlns:rdf="a" xmlns:dc="b"><channel/><item rdf:about="abc"><title>rdf</title><dc:date>now</dc:date></item></rdf:RDF>`, feed, "RSS 1.0", 1, Item{Title: "rdf", Published: "now"}},
	} {
		t.Run(tc.fmt, func(t *testing.T) {
			b, err := Parse(append([]byte{239, 187, 191}, []byte(tc.raw)...), base, tc.p, inbox)
			if err != nil || b.Format != tc.fmt || b.Matched != tc.n || len(b.Items) != tc.n || b.Total != tc.n+b.Duplicates {
				t.Fatal(b, err)
			}
			first := b.Items[0]
			if len(first.Key) != 22 {
				t.Fatal("key")
			}
			first.Key = ""
			if first != tc.first {
				t.Fatalf("%+v", first)
			}
			if tc.n > 1 && b.Items[1].URL != "" {
				t.Error("untrusted URI retained")
			}
		})
	}
}
func TestFiltersAndIdentity(t *testing.T) {
	o := plan.Output{Type: "inbox", Include: " one \n更新", Exclude: "广告"}
	b, err := Parse([]byte(rss), base, feed, o)
	if err != nil || b.Total != 4 || b.Duplicates != 1 || b.Matched != 2 || b.Items[1].Summary != "更新 发布" {
		t.Fatal(b, err)
	}
	c, _ := Parse([]byte(strings.Replace(rss, "ONE", "one amended", 1)), base, feed, o)
	if c.Items[0].Key != b.Items[0].Key {
		t.Error("GUID precedence")
	}
	c, err = Parse([]byte("[]"), base, plan.Processor{Type: "json-list", Title: "/name"}, inbox)
	if err != nil || c.Total != 0 || c.Items == nil {
		t.Fatal(c, err)
	}
	if _, ok := jsondata.Lookup([]any{"ok"}, "/00"); ok {
		t.Fatal("noncanonical index")
	}
}
func TestInvalidDocuments(t *testing.T) {
	for i, s := range []string{"", "<html/>", "<rss/>", "<rss><channel/>", "<feed/><feed/>", "<feed/>oops", "<feed><entry/></feed>", "<feed>\x00</feed>", "<feed>\xff</feed>", `<!DOCTYPE rss [<!ENTITY x SYSTEM "file:///none">]><rss><channel/></rss>`, `<feed><?bad x?></feed>`, `<feed>&bad;</feed>`, `{"items":[]}`, jf + `{}`, jf[:len(jf)-2], strings.Replace(jf, `"items"`, `"items":[],"items"`, 1), strings.Repeat("<feed>", 49) + strings.Repeat("</feed>", 49), "<feed>" + strings.Repeat("<entry><title>x</title></entry>", 501) + "</feed>", "<feed>" + strings.Repeat("<a/>", 60000) + "</feed>"} {
		if _, err := Parse([]byte(s), base, feed, inbox); err == nil {
			t.Errorf("accepted invalid feed %d", i)
		}
	}
	for i, s := range []string{jl[:len(jl)-1], jl + "null", strings.Replace(jl, "id", "bad", 1), strings.Replace(jl, "title", "bad", 1), strings.Replace(jl, "t/est", "bad", 1), strings.Repeat("[", 49) + strings.Repeat("]", 49), `[]`} {
		if _, err := Parse([]byte(s), base, list, inbox); err == nil {
			t.Errorf("accepted invalid list %d", i)
		}
	}
	if _, err := Parse(bytes.Repeat([]byte("a"), MaxBytes+1), base, feed, inbox); err == nil {
		t.Error("size")
	}
	for _, url := range []string{"javascript:abc", "data:abc", "file:///a", "https:abc", `\\host`, "//user@host", "http://host:0", strings.Repeat("x", 2049)} {
		if got := resolve(base, url); got != "" {
			t.Errorf("unsafe: %q", got)
		}
	}
}
func FuzzDocuments(f *testing.F) {
	for _, s := range []string{rss, atom, jf, jl, `<!-- -->`, `[]`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, p := range []plan.Processor{feed, list} {
			b, err := Parse(data, base, p, inbox)
			if err != nil {
				continue
			}
			if len(b.Items) != b.Matched || b.Matched+b.Duplicates > b.Total || b.Total > MaxItems {
				t.Fatal("counts")
			}
			for _, it := range b.Items {
				if !utf8.ValidString(it.Title+it.Summary) || len(it.Title) > 320 || len(it.Summary) > 800 || len(it.Key) != 22 {
					t.Fatal("invalid normalization")
				}
			}
		}
	})
}

func TestAttachmentAndPermalink(t *testing.T) {
	raw := `<rss><channel><item><guid>https://example.invalid/post</guid><enclosure url="/media"/></item>
<item><guid isPermaLink="false">https://example.invalid/no-link</guid><enclosure url="audio"/></item></channel></rss>`
	b, err := Parse([]byte(raw), base, feed, inbox)
	if err != nil || b.Matched != 2 || b.Items[0].URL != "https://example.invalid/post" || b.Items[1].URL != "" || b.Items[1].Attachment != "https://example.invalid/news/audio" {
		t.Fatal(b, err)
	}
	p := plan.Processor{Type: "json-list", Title: "/name", Attachment: "/file"}
	b, err = Parse([]byte(`[{"name":"song","file":"file:///bad"},{"name":"talk","file":"/talk.opus"}]`), base, p, inbox)
	if err != nil || b.Matched != 2 || b.Items[0].Attachment != "" || b.Items[1].Attachment != "https://example.invalid/talk.opus" {
		t.Fatal(b, err)
	}
}
