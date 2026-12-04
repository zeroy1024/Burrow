package persistence

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/zeroy1024/Burrow/internal/store"
	"github.com/zeroy1024/Burrow/internal/transfer"
)

type transferCheckpointHeader struct {
	EntryName   string
	Total, Done int64
}

func EncodeTransferCheckpoint(job *transfer.Job, node *transfer.Node) (state, header []byte, err error) {
	state, err = json.Marshal(transfer.SnapshotNodeState(node))
	if err != nil {
		return nil, nil, err
	}
	name := job.Name
	if job.Root.Destination != "" {
		name = transfer.Base(!job.SourceRemote, job.Root.Destination)
	}
	header, err = json.Marshal(transferCheckpointHeader{EntryName: name, Total: job.Total, Done: job.DoneBytes})
	return state, header, err
}

func applyTransferCheckpoints(task *transfer.SavedTask, parts []store.TransferCheckpoint) error {
	nodes := map[string]*transfer.SavedNode{}
	var index func(*transfer.SavedNode)
	index = func(node *transfer.SavedNode) {
		if node == nil {
			return
		}
		nodes[node.Source] = node
		for _, child := range node.Children {
			index(child)
		}
	}
	index(task.Root)
	paths := make(map[string]int, len(task.Temporary))
	for _, name := range task.Temporary {
		paths[name]++
	}
	var header *transferCheckpointHeader
	for _, part := range parts {
		if part.Source == "" {
			if header != nil {
				return errors.New("duplicate transfer checkpoint header")
			}
			if err := json.Unmarshal(part.Value, &header); err != nil {
				return err
			}
			continue
		}
		node := nodes[part.Source]
		if node == nil {
			return errors.New("transfer checkpoint has no manifest node")
		}
		var patch transfer.SavedNode
		if err := json.Unmarshal(part.Value, &patch); err != nil {
			return err
		}
		if patch.Source != node.Source || len(patch.Children) != 0 {
			return errors.New("invalid transfer checkpoint node identity")
		}
		for _, name := range []string{node.StageDirectory, node.Temporary} {
			if name != "" && paths[name] > 0 {
				paths[name]--
			}
		}
		for _, name := range []string{patch.StageDirectory, patch.Temporary} {
			if name != "" {
				paths[name]++
			}
		}
		patch.Children = node.Children
		*node = patch
	}
	if header == nil {
		return errors.New("missing transfer checkpoint header")
	}
	task.Entry.Name, task.Total, task.DoneBytes = header.EntryName, header.Total, header.Done
	task.Temporary = task.Temporary[:0]
	for name, count := range paths {
		for range count {
			task.Temporary = append(task.Temporary, name)
		}
	}
	slices.Sort(task.Temporary)
	return nil
}
