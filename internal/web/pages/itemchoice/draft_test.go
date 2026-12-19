package itemchoice

import (
	"net/url"
	"reflect"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
)

const now, later = collection.ItemsNow, collection.ItemsLater

func TestDraft(t *testing.T) {
	item := func(id int64, path, to string) change { return change{Item: id, Path: path, To: to} }
	for _, tt := range []struct {
		name      string
		add, want draft
	}{
		{"an item twice", draft{item(1, "/s/a/x", later), item(2, "/s/a/y", later), item(1, "/s/a/x", now)}, draft{item(2, "/s/a/y", later), item(1, "/s/a/x", now)}},
		{"a folder after its items", draft{item(1, "/s/a/x", later), item(2, "/s/ab/y", later), {Path: "/s/a/b", To: later}, {Path: "/s/a", To: now}},
			draft{item(2, "/s/ab/y", later), {Path: "/s/a", To: now}}},
		{"a folder and exceptions", draft{{Path: "/s/a", To: later}, item(1, "/s/a/x", now)}, draft{{Path: "/s/a", To: later}, item(1, "/s/a/x", now)}},
		{"names", draft{item(1, "/s/a/Film-1", later), item(2, "/s/a/y", later), {Path: "/s/a", Names: "my film", To: now}, {Path: "/s/a", Names: "FILM", To: later}},
			draft{item(2, "/s/a/y", later), {Path: "/s/a", Names: "FILM", To: later}}},
		{"names after a folder", draft{{Path: "/s/a", To: later}, {Path: "/s/a", Names: "film", To: now}}, draft{{Path: "/s/a", To: later}, {Path: "/s/a", Names: "film", To: now}}},
	} {
		var got draft
		for _, c := range tt.add {
			got = got.add(c)
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: %+v, want %+v", tt.name, got, tt.want)
		}
		if again := readDraft(got.encode()); !reflect.DeepEqual(again, got) {
			t.Errorf("%s: %s is read as %+v", tt.name, got.encode(), again)
		}
	}

	d := draft{item(1, "/s/a/x", later), item(2, "/s/b/y", later), {Path: "/s/b", To: now}}
	if got, want := d.without([]int64{1, 7}), d[1:]; !reflect.DeepEqual(got, want) {
		t.Errorf("without a gone item: %+v", got)
	}
	if got, want := d.in([]collection.Folder{{Path: "/s/a"}}), d[:1]; !reflect.DeepEqual(got, want) {
		t.Errorf("without the folder b: %+v", got)
	}
	if got := readDraft("{"); got != nil {
		t.Errorf("nonsense is read as %+v", got)
	}
}

func TestTicked(t *testing.T) {
	v := url.Values{
		fieldWas:  {"tree:/s/a", "item:1:/s/b/x:y", "item:2:/s/b/z", "list:/s/b/c"},
		fieldTick: {"item:1:/s/b/x:y", "item:3:/s/b/w", "tree:/s/c", "list:/s/b/c", "item:0:/s", "item:x:/s", "nonsense", "tree:"},
	}
	want := []change{
		{Path: "/s/c", To: now}, {Path: "/s/a", To: later},
		{Item: 3, Path: "/s/b/w", To: now}, {Item: 2, Path: "/s/b/z", To: later},
	}
	if got := ticked(v); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}
