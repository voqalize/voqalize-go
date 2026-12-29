package voice

import (
	"context"
	"testing"

	"github.com/voqalize/voqalize-go"
)

// A redial goes on with the core of the socket that dropped. What Python's
// demos do is start a new brain, whose queue is empty, and give it the old
// one's history, so the expected histories here are those of
//
//	new = type(old)(...); new.__dict__.update({k: v for k, v in vars(old).items() if k != "_awaiting"})

func TestAfterARedialAFinalizeIsForTheNewSocketsUnit(t *testing.T) {
	r := newRig(join(text("First, spoken and never finalized."), text("Second answer.")))
	r.turn(t)
	r.core.ForgetUnfinalized()
	r.turn(t)
	r.finalize(t, 1, "Second", "Second answer.")
	equal(t, "history", r.history(), []string{
		"user: hello", "model: First, spoken and never finalized.", "user: hello", "model: Second"})
	// Nothing is awaited now: a finalize for a unit this core did not open is
	// kept as words of its own, as the greeting's is.
	r.finalize(t, 2, "Welcome back.", "Welcome back.")
	equal(t, "last", r.history()[4], "model: Welcome back.")
}

// redialing drops the socket while its Start is being taken.
type redialing struct {
	voqalize.Speaker
	core *VoiceCore[*fTurn, *fRequest]
}

func (d redialing) Start() (int64, error) {
	id, err := d.Speaker.Start()
	d.core.ForgetUnfinalized()
	return id, err
}

func TestAUnitOfTheDroppedSocketDoesNotJoinTheNewQueue(t *testing.T) {
	r := newRig(join(text("Old."), text("New.")))
	old := redialing{&recSpeaker{ctx: context.Background()}, r.core}
	if err := r.core.SayLine(old, "Old line.", SayLineOptions{Remember: true}); err != nil {
		t.Fatal(err)
	}
	if err := r.core.OnUserMessage(context.Background(), nil, voqalize.UserMessage{Text: "hi"}, old); err != nil {
		t.Fatal(err)
	}
	r.turn(t)
	r.finalize(t, 1, "Ne", "New.")
	equal(t, "history", r.history(), []string{"model: Old line.", "user: hi", "model: Old.", "user: hello", "model: Ne"})
}
