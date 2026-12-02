package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/wuxiaobai24/weave"
)

func cmdSessions(args []string) error {
	fs := newFlags("sessions")
	machine := fs.String("machine", "", "限定 machine")
	harness := fs.String("harness", "", "限定 harness")
	since := fs.String("since", "", "最早开始时间，接受 7d、24h 或 RFC3339")
	limit := fs.Int("limit", 30, "每页条数")
	offset := fs.Int("offset", 0, "跳过条数")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *limit < 1 || *offset < 0 {
		return fmt.Errorf("sessions 只接受选项，--limit 必须大于 0，--offset 必须大于或等于 0")
	}
	from, err := weave.ParseSince(*since, time.Now())
	if err != nil {
		return err
	}
	db, err := weave.Open(weave.DbPath(dataFlag(*data)))
	if err != nil {
		return err
	}
	defer db.Close()
	ctx := context.Background()
	f := weave.SessionFilter{
		Machine: *machine, Harness: *harness, Since: from, Limit: *limit, Offset: *offset,
	}
	total, err := weave.SessionsTotal(ctx, db, f)
	if err != nil {
		return err
	}
	list, err := weave.Sessions(ctx, db, f)
	if err != nil {
		return err
	}
	if *asJSON {
		out := struct {
			Total    int                    `json:"total"`
			Sessions []weave.SessionSummary `json:"sessions"`
		}{Total: total, Sessions: make([]weave.SessionSummary, 0, len(list))}
		for _, session := range list {
			out.Sessions = append(out.Sessions, session.Summary())
		}
		return json.NewEncoder(os.Stdout).Encode(out)
	}
	if len(list) > 0 {
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tMACHINE\tHARNESS\tSTARTED (UTC)\tEVENTS\tTITLE")
		for _, s := range list {
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%d\t%s\n", s.ID, s.Machine, s.Harness,
				s.StartedAt, s.NMsg, strings.Join(strings.Fields(s.Title), " "))
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(os.Stdout, "本页 %d 条，共 %d 条\n", len(list), total)
	return err
}
