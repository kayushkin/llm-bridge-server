package agentsummary

import (
	"fmt"
	"sort"
	"strings"

	"github.com/kayushkin/llm-bridge/msg"
)

// RenderForTurn is the agents part as the home session's turn reads it: one
// line a session, the chats with a question waiting on the person first, held
// to budget bytes. Render, the full form with each chat's goal and latest
// changes, stays what GET /agent-summary answers; the turn gets this and
// fetches the full form when a question needs it.
//
// Until 2026-12-07 the turn got the full form: 23,250 bytes for 40 sessions,
// while a turn takes about 9,000, and a cap of 15 chats a category dropped 39
// more chats unseen, some of them waiting on the person.
//
// What does not fit is counted, never dropped in silence: the part ends with
// how many sessions of each kind it left out and listAllCall, the call that
// lists them.
func (s Summary) RenderForTurn(budget int, listAllCall string) string {
	var waiting, working, otherChats, tasks, others []SessionRow
	var peerBlocks []renderBlock
	for _, group := range s.Groups {
		if group.Category == CatPeer {
			peerBlocks = append(peerBlocks, peerBlock(group))
			continue
		}
		for _, row := range group.Rows {
			switch {
			case group.Category == CatChat && len(openLooseEnds(row.Brief)) > 0:
				waiting = append(waiting, row)
			case group.Category == CatChat && isWorking(row.State):
				working = append(working, row)
			case group.Category == CatChat:
				otherChats = append(otherChats, row)
			case group.Category == CatTask && (isWorking(row.State) || row.State == "error"):
				tasks = append(tasks, row)
			case group.Category != CatTask && isWorking(row.State):
				others = append(others, row)
			}
		}
	}
	sort.SliceStable(waiting, func(i, j int) bool { return newestLooseEnd(waiting[i]) > newestLooseEnd(waiting[j]) })

	sections := []renderSection{
		{title: "CHATS WITH A QUESTION WAITING ON THE PERSON", noun: "chat(s) with a question", blocks: rowBlocks(waiting, true)},
		{title: "CHATS WORKING", noun: "working chat(s)", blocks: rowBlocks(working, true)},
		{title: "TASKS RUNNING OR FAILED", noun: "task(s)", blocks: rowBlocks(tasks, false)},
		{title: "OTHER SESSIONS RUNNING", noun: "other session(s)", blocks: rowBlocks(others, false)},
		{title: fmt.Sprintf("OTHER CHATS IN THE LAST %d H, NO QUESTION OPEN", DefaultWindowHours), noun: "other chat(s)", blocks: rowBlocks(otherChats, false)},
	}
	for _, block := range peerBlocks {
		sections = append(sections, renderSection{title: block.title, noun: block.noun, blocks: block.rows})
	}
	return fitSections(sections, budget, listAllCall)
}

type renderBlock struct {
	title string
	noun  string
	rows  []string
}

type renderSection struct {
	title  string
	noun   string
	blocks []string
}

// fitSections writes each section's title and as many of its blocks as fit
// in budget, in order, keeping room for the closing line that counts what was
// left out and names listAllCall. A section with nothing in it is left out.
func fitSections(sections []renderSection, budget int, listAllCall string) string {
	var b strings.Builder
	var leftOut []string
	reserve := 200 + len(listAllCall)
	for _, section := range sections {
		if len(section.blocks) == 0 {
			continue
		}
		title := fmt.Sprintf("## %s (%d)\n", section.title, len(section.blocks))
		shown := 0
		for _, block := range section.blocks {
			extra := len(block)
			if shown == 0 {
				extra += len(title)
			}
			if b.Len()+extra > budget-reserve {
				break
			}
			if shown == 0 {
				b.WriteString(title)
			}
			b.WriteString(block)
			shown++
		}
		if missing := len(section.blocks) - shown; missing > 0 {
			leftOut = append(leftOut, fmt.Sprintf("%d %s", missing, section.noun))
		}
	}
	if len(leftOut) > 0 {
		fmt.Fprintf(&b, "## NOT SHOWN, to keep this part short: %s. List them: %s\n", strings.Join(leftOut, ", "), listAllCall)
	}
	return b.String()
}

// rowBlocks writes each row as one line, with its open questions and the
// orchestrator's remarks under it, and with what it is doing now when detail
// is set.
func rowBlocks(rows []SessionRow, detail bool) []string {
	blocks := make([]string, 0, len(rows))
	for _, row := range rows {
		var b strings.Builder
		sessionTag := "session:" + row.SessionID
		if row.ServerName != "" {
			sessionTag = row.ServerName + " " + sessionTag
		}
		fmt.Fprintf(&b, "- [%s] %s [%s]", row.State, row.Name, sessionTag)
		if row.Task != nil {
			fmt.Fprintf(&b, " [task:%s]", row.Task.CardID)
		}
		if detail && row.Brief != nil && row.Brief.Brief != nil && row.Brief.Brief.CurrentStep != "" {
			fmt.Fprintf(&b, " now: %s", trim(row.Brief.Brief.CurrentStep, 140))
		}
		b.WriteString("\n")
		for _, looseEnd := range openLooseEnds(row.Brief) {
			fmt.Fprintf(&b, "    asks [%s] (%s): %s\n", looseEnd.ID, looseEnd.CreatedAt.UTC().Format("01-02 15:04Z"), trim(looseEnd.Text, 180))
		}
		for _, remark := range row.Remarks {
			fmt.Fprintf(&b, "    your remark [%s]: %s\n", remark.ID, trim(remark.Text, 140))
		}
		blocks = append(blocks, b.String())
	}
	return blocks
}

// peerBlock is a connected server's running sessions, each id marked as
// that server's, and why its sessions could not be read when they could not.
func peerBlock(group Group) renderBlock {
	block := renderBlock{
		title: fmt.Sprintf("PEER SERVER %s, connection %s; these session ids are %s's, not this server's", group.ServerName, group.PeerConnectionID, group.ServerName),
		noun:  "session(s) on " + group.ServerName,
	}
	if group.Error != "" {
		block.rows = append(block.rows, "- could not read its sessions: "+trim(group.Error, 200)+"\n")
	}
	var running []SessionRow
	for _, row := range group.Rows {
		if isWorking(row.State) {
			running = append(running, row)
		}
	}
	block.rows = append(block.rows, rowBlocks(running, false)...)
	return block
}

func isWorking(state string) bool {
	switch state {
	case "running", "tool_running", "starting":
		return true
	}
	return false
}

func openLooseEnds(view *msg.SessionBriefView) []msg.LooseEnd {
	if view == nil {
		return nil
	}
	var open []msg.LooseEnd
	for _, looseEnd := range view.LooseEnds {
		if looseEnd.State == msg.LooseEndOpen {
			open = append(open, looseEnd)
		}
	}
	return open
}

func newestLooseEnd(row SessionRow) string {
	newest := ""
	for _, looseEnd := range openLooseEnds(row.Brief) {
		if stamp := looseEnd.CreatedAt.UTC().Format("2006-01-02T15:04:05"); stamp > newest {
			newest = stamp
		}
	}
	return newest
}
