package vault

import (
	"errors"
	"slices"
	"sort"
)

type RenameChange struct {
	Key              string `json:"key"`
	ExpectedRevision string `json:"expected_revision"`
	NewKey           string `json:"new_key"`
}
type DeleteChange struct {
	Key           string   `json:"key"`
	ExpectedHeads []string `json:"expected_heads"`
}

// These operations are human-only. Deletion appends an authenticated tombstone.
func (v *Vault) Rename(in RenameChange) (Summary, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.fresh(); err != nil {
		return Summary{}, err
	}
	if v.cfg.Format < 2 {
		return Summary{}, ErrUpgrade
	}
	x, err := v.ready(in.Key)
	if err != nil {
		return Summary{}, err
	}
	if in.ExpectedRevision == "" || x.meta.Revision != in.ExpectedRevision {
		return Summary{}, ErrConflict
	}
	if in.NewKey == in.Key {
		return Summary{}, errors.New("新 key 与当前名称相同")
	}
	if err = v.availableName(in.NewKey, x.meta.EntryID); err != nil {
		return Summary{}, err
	}
	m := x.meta
	m.Key = in.NewKey
	m.Revision = newID()
	m.Parents = []string{x.meta.Revision}
	m.UpdatedAt = stamp()
	if err = validateMetadata(m); err != nil {
		return Summary{}, err
	}
	doc, err := v.document(x)
	if err != nil {
		return Summary{}, err
	}
	return v.publishOne(m, doc)
}
func (v *Vault) Delete(in DeleteChange) (Summary, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.fresh(); err != nil {
		return Summary{}, err
	}
	if v.cfg.Format < 2 {
		return Summary{}, ErrUpgrade
	}
	it, parents, read, write, err := v.reviewHeads(in.Key, in.ExpectedHeads)
	if err != nil {
		return Summary{}, err
	}
	if it.state == "deleted" {
		return Summary{}, ErrDeleted
	}
	if len(itemGroups(it)) > 1 {
		return Summary{}, errors.New("当前分支的分组不一致，请先合并并确定分组，再删除")
	}
	m := it.heads[0].meta
	m.Key = in.Key
	m.Parents = parents
	m.Revision = newID()
	m.Deleted = true
	m.ReadPolicy = read
	m.WritePolicy = write
	m.UpdatedAt = stamp()
	return v.publishOne(m, Document{Format: "text", Attachments: []Attachment{}})
}

// CheckCreates validates a batch of AI-proposed new entries without mutating the vault.
// It returns any non-empty group names that do not yet exist in the vault.
func (v *Vault) CheckCreates(items []CreateEntry) ([]string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.fresh(); err != nil {
		return nil, err
	}
	return v.checkCreates(items)
}

func (v *Vault) checkCreates(items []CreateEntry) ([]string, error) {
	if len(items) == 0 || len(items) > MaxBatchEntries {
		return nil, errors.New("每次创建需包含 1–20 个条目")
	}
	existingGroups := map[string]bool{}
	for _, g := range v.groupCatalog() {
		if g.Name != "" {
			existingGroups[g.Name] = true
		}
	}
	seen := map[string]bool{}
	newGroupSet := map[string]bool{}
	totalBytes := 0
	for _, c := range items {
		if seen[c.Key] {
			return nil, errors.New("请求中 key 重复")
		}
		seen[c.Key] = true
		if v.items[c.Key] != nil {
			if v.items[c.Key].state == "deleted" {
				return nil, errors.New("目标 key 已被回收站条目占用，请更换名称或在网页恢复")
			}
			return nil, errors.New("目标 key 已存在，请更换名称或使用替换工具")
		}
		if c.Group != "" {
			if v.cfg.Format < 3 {
				return nil, ErrGroupUpgrade
			}
			if err := validateGroup(c.Group); err != nil {
				return nil, err
			}
			if !existingGroups[c.Group] {
				newGroupSet[c.Group] = true
			}
		}
		format := c.Format
		if format == "" {
			format = "text"
		}
		atts := c.Attachments
		if atts == nil {
			atts = []Attachment{}
		}
		m := Metadata{
			EntryID:     newID(),
			Revision:    newID(),
			Parents:     []string{},
			Key:         c.Key,
			Description: c.Description,
			Group:       c.Group,
			ReadPolicy:  Ask,
			WritePolicy: Ask,
			UpdatedAt:   stamp(),
		}
		d := Document{Value: c.Value, Format: format, Attachments: atts}
		if err := validateMetadata(m); err != nil {
			return nil, err
		}
		if err := validateDocument(d); err != nil {
			return nil, err
		}
		totalBytes += len(d.Value)
		for _, a := range d.Attachments {
			totalBytes += len(a.Data)
		}
		if totalBytes > MaxPayloadBytes {
			return nil, errors.New("批次内容超过 8 MiB，请拆分")
		}
	}
	newGroups := make([]string, 0, len(newGroupSet))
	for g := range newGroupSet {
		newGroups = append(newGroups, g)
	}
	sort.Strings(newGroups)
	return newGroups, nil
}

// CommitCreates publishes an approved batch of newly created entries with read/write policies forced to ask.
func (v *Vault) CommitCreates(items []CreateEntry) ([]Summary, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.fresh(); err != nil {
		return nil, err
	}
	if _, err := v.checkCreates(items); err != nil {
		return nil, err
	}
	b := batch{batchHeader: batchHeader{Format: v.cfg.Format, VaultID: v.cfg.VaultID, BatchID: newID(), Changes: []Metadata{}}}
	docs := make([]Document, 0, len(items))
	for _, c := range items {
		format := c.Format
		if format == "" {
			format = "text"
		}
		atts := c.Attachments
		if atts == nil {
			atts = []Attachment{}
		}
		m := Metadata{
			EntryID:     newID(),
			Revision:    newID(),
			Parents:     []string{},
			Key:         c.Key,
			Description: c.Description,
			Group:       c.Group,
			ReadPolicy:  Ask,
			WritePolicy: Ask,
			UpdatedAt:   stamp(),
		}
		d := Document{Value: c.Value, Format: format, Attachments: atts}
		b.Changes = append(b.Changes, m)
		docs = append(docs, d)
	}
	return v.publishBatch(b, docs)
}

// CheckDeletes validates a batch of deletion requests bound to expected revisions.
func (v *Vault) CheckDeletes(items []DeleteRequest, human bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.fresh(); err != nil {
		return err
	}
	return v.checkDeletes(items, human)
}

func (v *Vault) checkDeletes(items []DeleteRequest, human bool) error {
	if v.cfg.Format < 2 {
		return ErrUpgrade
	}
	if len(items) == 0 || len(items) > MaxBatchEntries {
		return errors.New("每次删除需包含 1–20 个条目")
	}
	seen := map[string]bool{}
	for _, d := range items {
		if seen[d.Key] {
			return errors.New("请求中 key 重复")
		}
		seen[d.Key] = true
		x, err := v.ready(d.Key)
		if err != nil {
			return err
		}
		if d.ExpectedRevision == "" || d.ExpectedRevision != x.meta.Revision {
			return ErrConflict
		}
		if !human && x.meta.WritePolicy == Deny {
			return ErrDenied
		}
	}
	return nil
}

// CommitDeletes writes an atomic batch of tombstone records moving the targets to trash.
func (v *Vault) CommitDeletes(items []DeleteRequest, human bool) ([]Summary, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.fresh(); err != nil {
		return nil, err
	}
	if err := v.checkDeletes(items, human); err != nil {
		return nil, err
	}
	b := batch{batchHeader: batchHeader{Format: v.cfg.Format, VaultID: v.cfg.VaultID, BatchID: newID(), Changes: []Metadata{}}}
	docs := make([]Document, 0, len(items))
	for _, d := range items {
		x, err := v.ready(d.Key)
		if err != nil {
			return nil, err
		}
		m := x.meta
		m.Key = d.Key
		m.Parents = []string{x.meta.Revision}
		m.Revision = newID()
		m.Deleted = true
		m.UpdatedAt = stamp()
		b.Changes = append(b.Changes, m)
		docs = append(docs, Document{Format: "text", Attachments: []Attachment{}})
	}
	return v.publishBatch(b, docs)
}
func (v *Vault) publishOne(m Metadata, doc Document) (Summary, error) {
	b := batch{batchHeader: batchHeader{Format: v.cfg.Format, VaultID: v.cfg.VaultID, BatchID: newID(), Changes: []Metadata{m}}}
	out, err := v.publishBatch(b, []Document{doc})
	if err != nil {
		return Summary{}, err
	}
	if len(out) != 1 {
		return Summary{}, ErrUnavailable
	}
	return out[0], nil
}
func (v *Vault) availableName(key, entryID string) error {
	if it := v.items[key]; it != nil {
		for _, head := range it.heads {
			if head.meta.EntryID != entryID {
				return errors.New("目标 key 已被其他条目或回收站占用")
			}
		}
		if it.state != "ready" && it.state != "deleted" && it.state != "conflict" {
			return ErrUnavailable
		}
	}
	return nil
}
func (v *Vault) reviewHeads(key string, expected []string) (*item, []string, Policy, Policy, error) {
	it := v.items[key]
	if it == nil {
		return nil, nil, "", "", ErrNotFound
	}
	if it.state != "ready" && it.state != "conflict" && it.state != "deleted" {
		return nil, nil, "", "", ErrUnavailable
	}
	if len(expected) == 0 || len(expected) > MaxBatchEntries {
		return nil, nil, "", "", ErrConflict
	}
	id := it.heads[0].meta.EntryID
	read, write := Allow, Allow
	actual := []string{}
	for _, head := range it.heads {
		if head.meta.EntryID != id {
			return nil, nil, "", "", errors.New("这是不同条目的同名冲突，暂不支持直接合并或删除；请保留备份")
		}
		if v.batchStates[head.batch.BatchID] != 2 {
			return nil, nil, "", "", ErrUnavailable
		}
		actual = append(actual, head.meta.Revision)
		read = restrictive(read, head.meta.ReadPolicy)
		write = restrictive(write, head.meta.WritePolicy)
	}
	supplied := slices.Clone(expected)
	sort.Strings(supplied)
	sort.Strings(actual)
	if !slices.Equal(actual, supplied) {
		return nil, nil, "", "", ErrConflict
	}
	return it, actual, read, write, nil
}
