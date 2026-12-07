package app

import (
	"testing"

	"lanmsg/internal/record"
	"lanmsg/internal/secret"
)

func TestADeletedRecordSaysSoAndKeepsNoBody(t *testing.T) {
	sec, _ := secret.New()
	a, _ := newNodeWithSecret(t, sec)

	if err := a.SendText("hello", nil); err != nil {
		t.Fatal(err)
	}
	views, _ := a.Records(10)
	if len(views) != 1 || views[0].Deleted {
		t.Fatalf("before the delete: %+v", views)
	}
	if err := a.DeleteRecord(record.ID{Origin: views[0].Origin, Seq: 1}); err != nil {
		t.Fatal(err)
	}

	views, _ = a.Records(10)
	if len(views) != 2 {
		t.Fatalf("after the delete there are %d records", len(views))
	}
	if !views[0].Deleted {
		t.Error("the deleted record is not marked as deleted")
	}
	if views[0].Body != "" {
		t.Errorf("the deleted record still has a body: %q", views[0].Body)
	}
	if views[1].Kind != string(record.KindDelete) {
		t.Errorf("the second record is %q, want a tombstone", views[1].Kind)
	}
	if views[1].Body != views[0].ID {
		t.Errorf("the tombstone names %q, want %q", views[1].Body, views[0].ID)
	}
}
