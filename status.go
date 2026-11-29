package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
)

type skillStatus struct {
	Name           string `json:"name"`
	Repo           string `json:"repo"`
	Ref            string `json:"ref"`
	Commit         string `json:"commit"`
	Tag            string `json:"tag,omitempty"`
	Pin            string `json:"pin"`
	UpstreamCommit string `json:"upstream_commit,omitempty"`
	UpstreamTag    string `json:"upstream_tag,omitempty"`
	Upstream       string `json:"upstream,omitempty"`
	Behind         int    `json:"behind"`
	Local          string `json:"local"`
	State          string `json:"state"`
	Error          string `json:"error,omitempty"`
}

func cmdStatus(args []string) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	root, jsonOut := commonFlags(fs)
	offline := fs.Bool("offline", false, "只看本地，不访问远程")
	if !parseOrFail(fs, args) {
		return 2
	}
	a, err := newApp(*root)
	if err != nil {
		return fail(err)
	}
	defer a.close()

	idxs, unknown := a.selectEntries(fs.Args())
	list := a.collectStatus(idxs, *offline)

	if *jsonOut {
		printJSON(struct {
			Root    string        `json:"root"`
			Skills  []skillStatus `json:"skills"`
			Unknown []string      `json:"unknown,omitempty"`
		}{a.root, list, unknown})
	} else if len(list) == 0 && len(unknown) == 0 {
		fmt.Println("lock 中没有登记任何技能（用 skillctl add 添加）")
	} else {
		printStatusTable(list)
		printStatusSummary(list)
		for _, n := range unknown {
			fmt.Fprintf(os.Stderr, "%s: 未在 lock 中\n", n)
		}
	}
	if len(unknown) > 0 || hasErrors(list) {
		return 2
	}
	return 0
}

func cmdCheck(args []string) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	root, jsonOut := commonFlags(fs)
	strict := fs.Bool("strict", false, "本地有改动或目录缺失也返回 1")
	if !parseOrFail(fs, args) {
		return 2
	}
	a, err := newApp(*root)
	if err != nil {
		return fail(err)
	}
	defer a.close()

	idxs, unknown := a.selectEntries(fs.Args())
	list := a.collectStatus(idxs, false)

	if *jsonOut {
		printJSON(struct {
			Root    string        `json:"root"`
			Skills  []skillStatus `json:"skills"`
			Unknown []string      `json:"unknown,omitempty"`
		}{a.root, list, unknown})
	} else if len(list) == 0 && len(unknown) == 0 {
		fmt.Println("lock 中没有登记任何技能")
	} else {
		printStatusTable(list)
		printStatusSummary(list)
	}

	code := 0
	stats := countStatus(list)
	switch {
	case len(unknown) > 0 || stats.err > 0:
		code = 2
	case stats.update > 0:
		code = 1
	case *strict && (stats.modified > 0 || stats.missing > 0):
		code = 1
	}
	if !*jsonOut && code != 0 {
		for _, st := range list {
			if st.Error != "" {
				fmt.Fprintf(os.Stderr, "%s: %s\n", st.Name, st.Error)
			}
		}
	}
	return code
}

func jsonEncoder() *json.Encoder {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc
}

func (a *app) collectStatus(idxs []int, offline bool) []skillStatus {
	list := make([]skillStatus, 0, len(idxs))
	for _, i := range idxs {
		list = append(list, a.statusOne(i, offline))
	}
	return list
}

func (a *app) statusOne(i int, offline bool) skillStatus {
	e := a.lock.Skills[i]
	st := skillStatus{
		Name:   e.Name,
		Repo:   e.Repo,
		Ref:    e.Ref,
		Commit: e.Commit,
		Tag:    e.Tag,
		Pin:    label(e.Commit, e.Tag),
		Behind: -1,
	}

	ts, err := hashTree(a.dest(e.Name))
	switch {
	case err != nil && os.IsNotExist(err):
		st.Local = "missing"
	case err != nil:
		st.Local = "error"
		st.Error = err.Error()
	case ts.Hash != e.TreeHash:
		st.Local = "modified"
	default:
		st.Local = "ok"
	}

	if offline {
		st.UpstreamCommit = e.Commit
		st.Upstream = st.Pin
	} else {
		sha, _, lerr := a.git.lsRemote(e.Repo, e.Ref)
		if lerr != nil {
			st.State = "error"
			st.Error = lerr.Error()
			return st
		}
		st.UpstreamCommit = sha
		st.UpstreamTag = e.Tag
		st.Upstream = label(sha, e.Tag)
		if sha != e.Commit {
			if tags, terr := a.git.tags(e.Repo); terr == nil {
				st.UpstreamTag = pickTag(tags[sha])
				st.Upstream = label(sha, st.UpstreamTag)
			}
			if n, rerr := a.git.revCount(e.Repo, e.Commit, sha, e.Path); rerr == nil {
				st.Behind = n
			}
		}
	}

	st.State = combineState(st.Local, st.UpstreamCommit != "" && st.UpstreamCommit != e.Commit)
	return st
}

func combineState(local string, update bool) string {
	switch local {
	case "missing":
		return "missing"
	case "error":
		return "error"
	case "modified":
		if update {
			return "update+modified"
		}
		return "modified"
	}
	if update {
		return "update"
	}
	return "ok"
}

func stateLabel(st skillStatus) string {
	switch st.State {
	case "update":
		if st.Behind > 0 {
			return fmt.Sprintf("update (+%d)", st.Behind)
		}
		return "update"
	case "update+modified":
		if st.Behind > 0 {
			return fmt.Sprintf("update (+%d) +modified", st.Behind)
		}
		return "update +modified"
	case "":
		return "ok"
	default:
		return st.State
	}
}

func printStatusTable(list []skillStatus) {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SKILL\tPIN\tUPSTREAM\tSTATE")
	for _, st := range list {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", st.Name, st.Pin, st.Upstream, stateLabel(st))
	}
	_ = w.Flush()
	for _, st := range list {
		if st.Error != "" {
			fmt.Fprintf(os.Stderr, "%s: %s\n", st.Name, st.Error)
		}
	}
}

type statusCounts struct {
	ok, update, modified, missing, err int
}

func countStatus(list []skillStatus) statusCounts {
	var c statusCounts
	for _, st := range list {
		switch st.State {
		case "ok":
			c.ok++
		case "update":
			c.update++
		case "modified":
			c.modified++
		case "update+modified":
			c.update++
			c.modified++
		case "missing":
			c.missing++
		case "error":
			c.err++
		default:
			if st.Error != "" {
				c.err++
			}
		}
	}
	return c
}

func printStatusSummary(list []skillStatus) {
	c := countStatus(list)
	parts := []string{
		fmt.Sprintf("%d ok", c.ok),
		fmt.Sprintf("%d 有更新", c.update),
		fmt.Sprintf("%d 本地有改动", c.modified),
		fmt.Sprintf("%d 缺失", c.missing),
	}
	if c.err > 0 {
		parts = append(parts, fmt.Sprintf("%d 错误", c.err))
	}
	fmt.Printf("\n共 %d 个技能: %s\n", len(list), strings.Join(parts, ", "))
}

func hasErrors(list []skillStatus) bool {
	for _, st := range list {
		if st.Error != "" || st.State == "error" {
			return true
		}
	}
	return false
}
