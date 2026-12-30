package refresh

import (
	"bytes"
	"context"

	"selene/internal/gittransport"
)

type savedRef struct {
	name      string
	old       string
	installed string
	existed   bool
}

func applyRefs(ctx context.Context, path string, adv *gittransport.Advertisement) ([]savedRef, error) {
	var saved []savedRef
	var script bytes.Buffer
	script.WriteString("start\x00")
	for _, ref := range adv.Refs {
		old, exists := refExists(ctx, path, ref.Name)
		script.WriteString("option no-deref\x00")
		if exists {
			script.WriteString("update " + ref.Name + "\x00" + ref.ID + "\x00" + old + "\x00")
		} else {
			script.WriteString("create " + ref.Name + "\x00" + ref.ID + "\x00")
		}
		saved = append(saved, savedRef{name: ref.Name, old: old, installed: ref.ID, existed: exists})
	}
	script.WriteString("prepare\x00commit\x00")
	if err := updateRefs(ctx, path, script.Bytes()); err != nil {
		return nil, err
	}
	return saved, nil
}

func compensate(ctx context.Context, path string, saved []savedRef) error {
	if len(saved) == 0 {
		return nil
	}
	var script bytes.Buffer
	script.WriteString("start\x00")
	for _, ref := range saved {
		script.WriteString("option no-deref\x00")
		if ref.existed {
			script.WriteString("update " + ref.name + "\x00" + ref.old + "\x00" + ref.installed + "\x00")
		} else {
			script.WriteString("delete " + ref.name + "\x00" + ref.installed + "\x00")
		}
	}
	script.WriteString("prepare\x00commit\x00")
	return updateRefs(ctx, path, script.Bytes())
}
