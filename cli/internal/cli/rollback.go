package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
)

const rollbackLong = `The sandbox keeps its ID, address, preview URLs, network rules, metadata and
deadline; its memory and disk become what they were when the snapshot was
taken. Files written after the snapshot are gone, and processes running now are
replaced by the ones running then. Commands and terminals attached to the
sandbox are disconnected: reconnect after the rollback.

Only a running sandbox can be rolled back, and only to a snapshot taken of it
(anona-compute snapshot create). To go back to another sandbox's snapshot, start
a new sandbox from it: anona-compute create --from-snapshot ID.

The sandbox's state from just before the rollback is saved first. If the
rollback fails partway, that save is kept as a snapshot and the error names it,
so nothing is lost; it is deleted when the rollback succeeds.`

func newRollbackCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "rollback SANDBOX_ID SNAPSHOT_ID|NAME",
		Short: "Roll a running sandbox back to one of its snapshots, keeping its ID",
		Long:  "Roll a running sandbox back to a snapshot taken of it (POST /sandboxes/{id}/rollback).\n\n" + rollbackLong,
		Args:  exactArgs(2, "SANDBOX_ID SNAPSHOT_ID|NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.rollback(args[0], args[1])
		},
	}
}

// recover is rollback to the newest snapshot of the sandbox when none is
// named: "recover from its last snapshot".
func newRecoverCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "recover SANDBOX_ID [SNAPSHOT_ID|NAME]",
		Short: "Roll a sandbox back to its last snapshot, keeping its ID",
		Long: "Roll a running sandbox back to its newest snapshot, or to the one named. The\n" +
			"same as anona-compute rollback, which needs the snapshot named.\n\n" + rollbackLong,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || len(args) > 2 {
				return usageErr("recover takes SANDBOX_ID and optionally SNAPSHOT_ID|NAME")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			snap := ""
			if len(args) == 2 {
				snap = args[1]
			} else {
				cl, _, err := a.client()
				if err != nil {
					return err
				}
				list, err := cl.ListSnapshots(a.ctx, args[0])
				if err != nil {
					return err
				}
				var newest *api.Snapshot
				for i := range list {
					s := &list[i]
					if s.Status == "lost" {
						continue
					}
					if newest == nil || s.CreatedAt.After(newest.CreatedAt) {
						newest = s
					}
				}
				if newest == nil {
					return fmt.Errorf("sandbox %s has no snapshot to recover from: take one with anona-compute snapshot create %s", args[0], args[0])
				}
				snap = newest.SnapshotID
				if !a.json() {
					fmt.Fprintf(a.stderr, "Rolling back to snapshot %s, taken %s\n", snap, newest.CreatedAt.Local().Format("2006-01-02 15:04:05"))
				}
			}
			return a.rollback(args[0], snap)
		},
	}
}

func (a *app) rollback(sandbox, snapshot string) error {
	cl, _, err := a.client()
	if err != nil {
		return err
	}
	res, err := cl.Rollback(a.ctx, sandbox, snapshot)
	if err != nil {
		if api.StatusOf(err) == 501 {
			return fmt.Errorf("this server does not support rolling a sandbox back yet: %w", err)
		}
		return err
	}
	if a.json() {
		a.emit(map[string]any{"sandbox_id": res.SandboxID, "snapshot_id": res.SnapshotID, "status": res.Status})
		return nil
	}
	fmt.Fprintf(a.stdout, "Rolled sandbox %s back to snapshot %s\n", res.SandboxID, res.SnapshotID)
	return nil
}
