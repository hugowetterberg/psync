package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	localv1 "github.com/hugowetterberg/psync/internal/gen/psync/local/v1"
	"github.com/hugowetterberg/psync/internal/localapi"
	"github.com/urfave/cli/v3"
)

func folderCommand() *cli.Command {
	return &cli.Command{
		Name:  "folder",
		Usage: "add and join parent folders",
		Description: "A parent folder is a directory whose immediate subdirectories are\n" +
			"projects. 'psync folder add <path>' makes a new one and prints its ID;\n" +
			"on the other machines, 'psync folder join <id> <path>' makes the\n" +
			"directory there the same folder.",
		Commands: []*cli.Command{
			folderAddCommand(),
			folderJoinCommand(),
			folderListCommand(),
		},
	}
}

func folderAddCommand() *cli.Command {
	return &cli.Command{
		Name:      addCommand,
		Usage:     "make a directory a new parent folder",
		ArgsUsage: "<path>",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			p, err := onePath(cmd)
			if err != nil {
				return err
			}

			c, err := clients(cmd)
			if err != nil {
				return err
			}

			res, err := c.Folders.AddFolder(ctx, &localv1.AddFolderRequest{Path: p})
			if err != nil {
				return fmt.Errorf("add folder: %w", err)
			}

			f := res.GetFolder()
			_, _ = fmt.Fprintf(cmd.Root().Writer,
				"Added %s as parent folder %s.\nOn the other machines: psync folder join %s <path>\n",
				f.GetPath(), f.GetFolderId(), f.GetFolderId())

			return nil
		},
	}
}

func folderJoinCommand() *cli.Command {
	return &cli.Command{
		Name:      "join",
		Usage:     "make a directory this machine's copy of an existing parent folder",
		ArgsUsage: "<folder ID> <path>",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() != 2 {
				return errors.New("usage: psync folder join <folder ID> <path>")
			}

			p, err := filepath.Abs(cmd.Args().Get(1))
			if err != nil {
				return fmt.Errorf("resolve path: %w", err)
			}

			c, err := clients(cmd)
			if err != nil {
				return err
			}

			res, err := c.Folders.JoinFolder(ctx, &localv1.JoinFolderRequest{
				FolderId: cmd.Args().Get(0), Path: p,
			})
			if err != nil {
				return fmt.Errorf("join folder: %w", err)
			}

			f := res.GetFolder()
			_, _ = fmt.Fprintf(cmd.Root().Writer, "Joined parent folder %s at %s.\n",
				f.GetFolderId(), f.GetPath())

			return nil
		},
	}
}

func folderListCommand() *cli.Command {
	return &cli.Command{
		Name:  listCommand,
		Usage: "list parent folders",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			c, err := clients(cmd)
			if err != nil {
				return err
			}

			res, err := c.Folders.ListFolders(ctx, &localv1.ListFoldersRequest{})
			if err != nil {
				return fmt.Errorf("list folders: %w", err)
			}

			if len(res.GetFolders()) == 0 {
				_, _ = fmt.Fprintln(cmd.Root().Writer, "No parent folders.")
			}

			for _, f := range res.GetFolders() {
				_, _ = fmt.Fprintf(cmd.Root().Writer, "%s  %s\n", f.GetFolderId(), f.GetPath())
			}

			return nil
		},
	}
}

func onePath(cmd *cli.Command) (string, error) {
	if cmd.Args().Len() != 1 {
		return "", fmt.Errorf("usage: psync %s <path>", cmd.FullName()[len("psync "):])
	}

	p, err := filepath.Abs(cmd.Args().First())
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}

	return p, nil
}

func projectCommand() *cli.Command {
	return &cli.Command{
		Name:  "project",
		Usage: "opt out of projects and back in",
		Description: "Opting out moves the local copy of a project to the trash as a unit and\n" +
			"stops syncing it; the other machines keep theirs. Opting back in within\n" +
			"30 days restores it from the trash and merges it with the peers' copies.",
		Commands: []*cli.Command{
			{
				Name:      "opt-out",
				Usage:     "stop storing and serving a project",
				ArgsUsage: "<folder ID or path> <project>",
				Action: func(ctx context.Context, cmd *cli.Command) error {
					return optProject(ctx, cmd, true)
				},
			},
			{
				Name:      "opt-in",
				Usage:     "take part in a project again",
				ArgsUsage: "<folder ID or path> <project>",
				Action: func(ctx context.Context, cmd *cli.Command) error {
					return optProject(ctx, cmd, false)
				},
			},
		},
	}
}

func optProject(ctx context.Context, cmd *cli.Command, out bool) error {
	if cmd.Args().Len() != 2 {
		return fmt.Errorf("usage: psync %s <folder ID or path> <project>",
			cmd.FullName()[len("psync "):])
	}

	c, err := clients(cmd)
	if err != nil {
		return err
	}

	folder, err := resolveFolder(ctx, c, cmd.Args().Get(0))
	if err != nil {
		return err
	}

	project := cmd.Args().Get(1)
	w := cmd.Root().Writer

	if out {
		_, err = c.Folders.OptOutProject(ctx, &localv1.OptOutProjectRequest{
			FolderId: folder, Project: project,
		})
		if err != nil {
			return fmt.Errorf("opt out: %w", err)
		}

		_, _ = fmt.Fprintf(w, "Opted out of %s; the local copy is in the trash for 30 days.\n", project)

		return nil
	}

	_, err = c.Folders.OptInProject(ctx, &localv1.OptInProjectRequest{
		FolderId: folder, Project: project,
	})
	if err != nil {
		return fmt.Errorf("opt in: %w", err)
	}

	_, _ = fmt.Fprintf(w, "Opted back in to %s.\n", project)

	return nil
}

// resolveFolder turns a folder ID or the path of a parent folder into the
// folder's ID.
func resolveFolder(ctx context.Context, c localapi.Clients, ref string) (string, error) {
	res, err := c.Folders.ListFolders(ctx, &localv1.ListFoldersRequest{})
	if err != nil {
		return "", fmt.Errorf("list folders: %w", err)
	}

	abs, _ := filepath.Abs(ref)

	for _, f := range res.GetFolders() {
		if f.GetFolderId() == ref || f.GetPath() == abs {
			return f.GetFolderId(), nil
		}
	}

	return "", fmt.Errorf("no parent folder with the ID or path %q; see 'psync folder list'", ref)
}
