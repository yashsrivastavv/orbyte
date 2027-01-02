package session

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

// What Orbyte tells an agent that was stopped in the middle of its task.
const (
	CarryOnAfterLimit   = "Your usage limit has reset. Carry on with the task you were working on from where you stopped; don't repeat work that is already done."
	CarryOnAfterError   = "You were stopped by an error of the service, which should be over now. Carry on with the task you were working on from where you stopped; don't repeat work that is already done."
	CarryOnAfterRestart = "You were cut off in the middle of your task because the computer or Orbyte restarted. Check what is already done (git status and your last step), start again anything that was running, such as servers or tests, and carry on from there."
)

// limitMenu is Claude Code's own menu at a usage limit (/rate-limit-options).
var limitMenu = regexp.MustCompile(`(?i)wait for limit to reset|continue automatically|usage credits|request more usage`)

// resumeMenu is the question Claude Code asks before it reopens a long
// conversation: from a summary, or as it was.
var resumeMenu = regexp.MustCompile(`(?i)^resume full session`)

// CarryOn tells a paused agent to go on with its task. Claude Code's own
// limit menu is closed first, and a "continue" it left ready in the message
// box is sent as it is.
func (m Manager) CarryOn(ctx context.Context, s domain.Session, say, note string) error {
	if s.Activity == domain.ActivityExited {
		_, err := m.Reopen(ctx, s, say, note)
		return err
	}
	screen, err := m.Runtime.Screen(ctx, s.Runtime)
	if err != nil {
		return err
	}
	if menu := openMenu(screen, s.IsCodex()); menu != nil {
		if !limitMenu.MatchString(strings.Join(menu.Options, "\n")) {
			return fmt.Errorf("%w: %s is asking “%s”", ErrMenuOpen, s.Name, menu.Question)
		}
		if err := m.Runtime.Keys(ctx, s.Runtime, "Escape"); err != nil {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
	if draft := strings.Trim(strings.ToLower(m.draftInTheWay(ctx, s)), " ."); draft == "continue" {
		done := Typing(s.Runtime)
		err = m.Runtime.Keys(ctx, s.Runtime, "Enter")
		done()
	} else {
		_, err = m.SendLogged(ctx, string(s.ID), "Orbyte", say, note)
	}
	if err != nil {
		return err
	}
	_, _ = m.Store.Update(ctx, s.ID, func(x *domain.Session) error { x.Carried++; return nil })
	return nil
}

// Reopen starts the agent again in its folder, with its conversation, and
// tells it to carry on.
func (m Manager) Reopen(ctx context.Context, s domain.Session, say, note string) (domain.Session, error) {
	byArg := !s.IsCodex() && !s.ViaTerminal() // Claude Code takes the message on its command line
	s, err := m.relaunch(ctx, s, s.Model, true, say, note)
	if err != nil {
		return s, err
	}
	_, _ = m.Store.Update(ctx, s.ID, func(x *domain.Session) error { x.Carried++; return nil })
	if byArg {
		m.Lifecycle.NoteSent(ctx, s.ID, "Orbyte", say, say)
		go m.keepConversation(context.WithoutCancel(ctx), s.ID)
		return s, nil
	}
	go func() {
		bg := context.WithoutCancel(ctx)
		time.Sleep(3 * time.Second)
		if _, err := m.SendLogged(bg, string(s.ID), "Orbyte", say, note); err != nil {
			_, _ = m.Store.Update(bg, s.ID, func(x *domain.Session) error { x.Resuming = false; return nil })
			m.Lifecycle.AddEvent(bg, s.ID, "warning", "", "Could not tell it to carry on: "+err.Error())
		}
	}()
	return s, nil
}

// keepConversation answers Claude Code's question about a long conversation
// (resume from a summary, or the full session) the way the agent was: in full.
func (m Manager) keepConversation(ctx context.Context, id domain.SessionID) {
	for range 15 {
		time.Sleep(2 * time.Second)
		s, err := m.Store.Get(ctx, id)
		if err != nil || s.Terminated || !s.Resuming {
			return
		}
		m.watchStartup(ctx, s)
		if s, err = m.Store.Get(ctx, id); err != nil || s.Asking == nil {
			continue
		}
		for i, o := range s.Asking.Options {
			if resumeMenu.MatchString(strings.TrimSpace(o)) {
				_, _ = m.Reply(ctx, string(id), Reply{Choice: fmt.Sprint(i + 1)})
				return
			}
		}
	}
}
