package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
)

// Named snapshots: E2B's create_snapshot, list_snapshots and delete_snapshot,
// and `create --from-snapshot` for Sandbox.create(snapshot_id).
func newSnapshotCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:     "snapshot",
		Aliases: []string{"snapshots", "snap"},
		Short:   "Take, list and delete named snapshots of sandboxes",
		Long: `A snapshot keeps a running sandbox's memory and disk, outlives the sandbox,
and starts any number of new sandboxes: anona-compute create --from-snapshot ID.
The sandbox keeps running while it is taken.

Snapshots count against your plan's paused-sandbox limit together with paused
sandboxes, and their storage is billed like a paused sandbox's. Free keeps a
snapshot 14 days; the paid plans keep it until you delete it. A snapshot can
stop being restorable after a platform upgrade; it is then marked lost.`,
		Args: noArgs,
	}
	c.AddCommand(newSnapshotCreateCmd(a), newSnapshotListCmd(a), newSnapshotInfoCmd(a), newSnapshotDeleteCmd(a))
	return c
}

type snapshotView struct {
	SnapshotID      string    `json:"snapshot_id"`
	Names           []string  `json:"names"`
	SourceSandboxID string    `json:"source_sandbox_id,omitempty"`
	TemplateID      string    `json:"template_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	Status          string    `json:"status,omitempty"`
	Size            string    `json:"size,omitempty"`
	CPUCount        int       `json:"cpu_count,omitempty"`
	MemoryMB        int       `json:"memory_mb,omitempty"`
	DiskSizeMB      int       `json:"disk_size_mb,omitempty"`
	SizeBytes       *int64    `json:"size_bytes"`
}

func viewOfSnapshot(s *api.Snapshot) snapshotView {
	names := s.Names
	if names == nil {
		names = []string{}
	}
	return snapshotView{SnapshotID: s.SnapshotID, Names: names, SourceSandboxID: s.SourceSandboxID, TemplateID: s.TemplateID,
		CreatedAt: s.CreatedAt, Status: s.Status, Size: s.Size, CPUCount: s.CPUCount, MemoryMB: s.MemoryMB,
		DiskSizeMB: s.DiskSizeMB, SizeBytes: s.SizeBytes}
}

func snapshotStorage(s *api.Snapshot) string {
	if s.SizeBytes == nil {
		return "-"
	}
	return formatBytes(*s.SizeBytes)
}

func newSnapshotCreateCmd(a *app) *cobra.Command {
	var name string
	var filesystem bool
	c := &cobra.Command{
		Use:   "create SANDBOX_ID",
		Short: "Take a snapshot of a running sandbox (it keeps running)",
		Long: `Take a named snapshot of a running sandbox (POST /sandboxes/{id}/snapshots) and
print its ID. With --name, the name can be used in place of the ID, and taking
another snapshot under the same name moves the name to it and deletes the older
snapshot.

Like fork, it is not retried once sent: list your snapshots before taking
another if the answer was lost.`,
		Args: exactArgs(1, "SANDBOX_ID"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if filesystem {
				return usageErr("--filesystem: filesystem-only snapshots are not available; a snapshot keeps memory and disk")
			}
			cl, _, err := a.client()
			if err != nil {
				return err
			}
			s, err := cl.CreateSnapshot(a.ctx, args[0], strings.TrimSpace(name))
			if err != nil {
				if api.StatusOf(err) == 501 {
					return fmt.Errorf("this server does not support named snapshots yet: %w", err)
				}
				return err
			}
			if a.json() {
				a.emit(viewOfSnapshot(s))
				return nil
			}
			fmt.Fprintln(a.stdout, s.SnapshotID)
			if s.Status == "uploading" {
				fmt.Fprintln(a.stderr, "The snapshot is still uploading: until it is done, sandboxes from it start only on the host it was taken on.")
			}
			return nil
		},
	}
	c.Flags().StringVar(&name, "name", "", "a name for the snapshot, usable in place of its ID")
	c.Flags().BoolVar(&filesystem, "filesystem", false, "filesystem only, without memory (not available; refused)")
	return c
}

func newSnapshotListCmd(a *app) *cobra.Command {
	var sandbox string
	c := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List your team's snapshots",
		Args:    noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, _, err := a.client()
			if err != nil {
				return err
			}
			list, err := cl.ListSnapshots(a.ctx, sandbox)
			if err != nil {
				return err
			}
			if a.json() {
				views := make([]snapshotView, 0, len(list))
				for i := range list {
					views = append(views, viewOfSnapshot(&list[i]))
				}
				emitList(a, views)
				return nil
			}
			if len(list) == 0 {
				fmt.Fprintln(a.stderr, "No snapshots.")
				return nil
			}
			tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "SNAPSHOT ID\tNAME\tSANDBOX\tTEMPLATE\tSTATUS\tSTORAGE\tCREATED")
			for i := range list {
				s := &list[i]
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.SnapshotID, dash(strings.Join(s.Names, ", ")), dash(s.SourceSandboxID),
					dash(s.TemplateID), dash(s.Status), snapshotStorage(s), s.CreatedAt.Local().Format(time.DateTime))
			}
			return tw.Flush()
		},
	}
	c.Flags().StringVar(&sandbox, "sandbox", "", "only the snapshots taken of this sandbox")
	return c
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func newSnapshotInfoCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "info SNAPSHOT_ID|NAME",
		Short: "Show a snapshot",
		Args:  exactArgs(1, "SNAPSHOT_ID|NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, _, err := a.client()
			if err != nil {
				return err
			}
			s, err := cl.GetSnapshot(a.ctx, args[0])
			if err != nil {
				return err
			}
			if a.json() {
				a.emit(viewOfSnapshot(s))
				return nil
			}
			tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintf(tw, "Snapshot ID\t%s\n", s.SnapshotID)
			fmt.Fprintf(tw, "Names\t%s\n", dash(strings.Join(s.Names, ", ")))
			fmt.Fprintf(tw, "Taken of\t%s\n", dash(s.SourceSandboxID))
			fmt.Fprintf(tw, "Template\t%s\n", dash(s.TemplateID))
			fmt.Fprintf(tw, "Status\t%s\n", dash(s.Status))
			if s.Size != "" {
				fmt.Fprintf(tw, "Size\t%s (%d vCPU, %d MiB memory, %d MiB disk)\n", s.Size, s.CPUCount, s.MemoryMB, s.DiskSizeMB)
			} else if s.CPUCount > 0 {
				fmt.Fprintf(tw, "Size\t%d vCPU, %d MiB memory, %d MiB disk\n", s.CPUCount, s.MemoryMB, s.DiskSizeMB)
			}
			fmt.Fprintf(tw, "Storage\t%s\n", snapshotStorage(s))
			fmt.Fprintf(tw, "Created\t%s\n", s.CreatedAt.Local().Format(time.DateTime))
			return tw.Flush()
		},
	}
}

func newSnapshotDeleteCmd(a *app) *cobra.Command {
	var yes bool
	c := &cobra.Command{
		Use:     "delete SNAPSHOT_ID|NAME",
		Aliases: []string{"rm"},
		Short:   "Delete a snapshot (sandboxes made from it keep running)",
		Args:    exactArgs(1, "SNAPSHOT_ID|NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return usageErr("deleting %s cannot be undone: pass --yes", args[0])
			}
			cl, _, err := a.client()
			if err != nil {
				return err
			}
			if err := cl.DeleteSnapshot(a.ctx, args[0]); err != nil {
				return err
			}
			if a.json() {
				a.emit(map[string]any{"deleted": args[0]})
			} else {
				fmt.Fprintf(a.stdout, "Deleted snapshot %s\n", args[0])
			}
			return nil
		},
	}
	c.Flags().BoolVarP(&yes, "yes", "y", false, "confirm the deletion")
	return c
}
