package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"mavlink-device-video-service/internal/config"
	"mavlink-device-video-service/internal/mediamtx"
	"mavlink-device-video-service/internal/recording"
)

const recordingUsage = `usage:
  recording status            show what is recorded
  recording off               stop recording everything
  recording on                record again (each DM Link as set for it)
  recording off <dm_link_id>  stop recording one DM Link
  recording on  <dm_link_id>  record that DM Link again
`

// runRecordingCommand is the operator's switch. It changes the state file and
// applies it to MediaMTX at once; the running service applies the same file
// again every few seconds, so the setting also survives restarts.
// It returns the process exit code: 0 done, 1 saved but not applied yet, 2 not done.
func runRecordingCommand(cfg *config.Config, args []string, out, errOut io.Writer) int {
	if len(args) < 1 || len(args) > 2 || (args[0] == "status" && len(args) != 1) {
		fmt.Fprint(errOut, recordingUsage)
		return 2
	}
	path := cfg.Recording.StateFile
	st, err := recording.LoadState(path)
	if err != nil {
		fmt.Fprintf(errOut, "cannot read the recording state: %v\n", err)
		return 2
	}

	switch verb := args[0]; verb {
	case "status":
		printRecordingState(out, st)
		return 0
	case "on", "off":
		record := verb == "on"
		if len(args) == 2 {
			id := strings.TrimSpace(args[1])
			if !recording.ValidLinkID(id) {
				fmt.Fprintf(errOut, "%q is not a DM Link id\n", args[1])
				return 2
			}
			st = st.SetLink(id, record)
		} else {
			st.Enabled = record
		}
	default:
		fmt.Fprint(errOut, recordingUsage)
		return 2
	}

	if err := recording.SaveState(path, st); err != nil {
		fmt.Fprintf(errOut, "cannot save the recording state: %v\n", err)
		return 2
	}
	printRecordingState(out, st)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	mtx := mediamtx.NewClient(cfg.MediaMTXAPIURL, cfg.MediaMTXTimeout)
	if _, err := recording.Apply(ctx, st, cfg.Recording.Dir, mtx); err != nil {
		fmt.Fprintf(errOut, "saved, but NOT applied: %v\nThe service keeps trying every %s and logs \"recording switch applied again\" when it worked.\n",
			err, cfg.ReconcileInterval)
		return 1
	}
	fmt.Fprintln(out, "applied.")
	return 0
}

func printRecordingState(out io.Writer, st recording.State) {
	if !st.Enabled {
		fmt.Fprintln(out, "recording: OFF for everything")
	} else {
		fmt.Fprintln(out, "recording: ON")
	}
	if len(st.Off) == 0 {
		return
	}
	note := "not recorded"
	if !st.Enabled {
		note = "stays off when recording is switched on again"
	}
	for _, id := range st.Off {
		fmt.Fprintf(out, "  DM Link %s: %s\n", id, note)
	}
}
