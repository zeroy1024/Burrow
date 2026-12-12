package app_test

import (
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

// Exercise the client contract without access to App internals or desktop hooks.
func TestClientCommandsSurviveRestart(t *testing.T) {
	ctx := t.Context()
	caps := app.Capabilities{DataDir: t.TempDir()}
	phone := app.New(caps, app.PhoneProfile())
	t.Cleanup(func() { _ = phone.Close() })
	if err := phone.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	var changed atomic.Bool
	unsubscribe := phone.SubscribeDirty(func(topic app.Topic) {
		if topic.Has(app.TopicCatalog) && len(phone.CatalogSnapshot().Hosts) > 0 {
			changed.Store(true)
		}
	})
	defer unsubscribe()
	in := app.NewSiteInput(app.ScopeSSH)
	in.Host, in.User, in.Password = "bastion.example", "tester", "temporary"
	ep, secret, err := phone.QuickSite(in)
	if err != nil || ep.Host != in.Host || secret != in.Password || phone.HasHost(ep.ID) {
		t.Fatalf("quick connect modified the catalog or lost the temporary credentials: %v", err)
	}
	key, err := phone.GenerateKey(ctx, app.KeyInput{Name: "client", KeyType: "Ed25519"})
	if err != nil {
		t.Fatal(err)
	}
	in.Auth, in.KeyID, in.Password = "key", key.ID, ""
	in.CreateGroup, in.Group = true, "Demo"
	host, err := phone.SaveSite(ctx, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !changed.Load() {
		t.Fatal("no notification after publishing the saved host")
	}
	gateway, err := phone.SaveGateway(ctx, app.GatewayInput{Gateway: app.GatewayRecord{Kind: "ssh", Name: "jump", SSHProfileID: host.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if err := phone.DeleteKey(ctx, key.ID, app.KeyReferences{}); err == nil {
		t.Fatal("deleted a referenced key")
	}
	if err := phone.DeleteSite(ctx, host.ID); err == nil {
		t.Fatal("deleted the source of an SSH gateway")
	}

	prefs := phone.Preferences()
	if err := <-phone.SaveAdvancedPreference(ctx, "ssh", true); err != nil {
		t.Fatal(err)
	}
	prefs.TransferParallel = 2
	if err := phone.UpdatePreferences(prefs); err != nil {
		t.Fatal(err)
	}
	if err := phone.PrepareQuit(ctx); err != nil {
		t.Fatal(err)
	}

	tablet := app.New(caps, app.TabletProfile())
	defer func() { _ = tablet.Close() }()
	if err := tablet.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	route, err := tablet.PrepareGatewayTest(gateway.ID)
	if err != nil {
		t.Fatal(err)
	}
	hops := route.Route()
	if len(hops) != 1 || hops[0].SSH == nil || hops[0].SSH.ID != host.ID || hops[0].SSH.KeyID != key.ID {
		t.Fatal("gateway lost its source or key on restart")
	}
	if prefs := tablet.Preferences(); prefs.TransferParallel != 2 || !prefs.ModalAdvancedOpen["ssh"] {
		t.Fatal("independent preference changes did not survive restart")
	}
	if err := tablet.DeleteGateway(ctx, gateway.ID, app.WorkspaceRefs{}); err != nil {
		t.Fatal(err)
	}
	if err := tablet.DeleteSite(ctx, host.ID); err != nil {
		t.Fatal(err)
	}
	if err := tablet.DeleteKey(ctx, key.ID, app.KeyReferences{}); err != nil {
		t.Fatal(err)
	}
}

func TestClientProtectionFields(t *testing.T) {
	req := app.ProtectionChangeRequest{Kind: app.ProtectionChange, New: "tiny", Confirm: "other"}
	issues := req.FieldErrors()
	if !errcode.IsCode(issues[app.ProtectionCurrentField], "messageEnterTheCurrentPassword") ||
		!errcode.IsCode(issues[app.ProtectionNewField], "messageTheUnlockPasswordMustBeCharactersLong") ||
		!errcode.IsCode(issues[app.ProtectionConfirmField], "messageThePasswordsDoNotMatch") {
		t.Fatalf("wrong field errors: %v", issues)
	}
	req.Kind, req.Current = app.ProtectionDisable, "current"
	if issues := req.FieldErrors(); issues != [app.ProtectionFieldCount]error{} {
		t.Fatalf("disable requires new password: %v", issues)
	}
	req.Kind, req.Current, req.New, req.Confirm = app.ProtectionEnable, "", "strong", "strong"
	if issues := req.FieldErrors(); issues != [app.ProtectionFieldCount]error{} {
		t.Fatalf("enable requires current password: %v", issues)
	}
}

func TestConflictQueueRejectsLateAnswersAndIsolatesBatches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		queue := app.NewConflictQueue(nil)
		defer queue.Close()
		ask := func(view string, task, batch int) <-chan app.ConflictAction {
			ch := make(chan app.ConflictAction, 1)
			go func() {
				a, err := queue.ResolveConflict(t.Context(), app.ConflictRequest{ViewID: view, TaskID: task, BatchID: batch})
				if err != nil {
					t.Errorf("task %d: %v", task, err)
				}
				ch <- a.Action
			}()
			synctest.Wait()
			return ch
		}
		cancel := app.ConflictDecision{Action: app.ConflictCancel}
		first := ask("one", 1, 10)
		sibling := ask("one", 2, 10)
		other := ask("two", 3, 20)
		prompt, ok := queue.Next(nil, "one")
		if !ok || prompt.Request.TaskID != 1 || !queue.Answer(prompt.ID, cancel) {
			t.Fatal("could not cancel the first batch")
		}
		if <-first != app.ConflictCancel || <-sibling != app.ConflictCancel || queue.Len() != 1 {
			t.Fatal("cancellation affected the wrong tasks")
		}
		retry := ask("one", 1, 10)
		if queue.Answer(prompt.ID, cancel) {
			t.Fatal("late answer was applied to a later question")
		}
		next, ok := queue.Next(nil, "one")
		if !ok || next.ID == prompt.ID || !queue.Answer(next.ID, app.ConflictDecision{Action: app.ConflictSkip}) || <-retry != app.ConflictSkip {
			t.Fatal("retry did not receive its own answer")
		}
		queue.Close()
		if <-other != app.ConflictPause || <-ask("two", 4, 20) != app.ConflictPause {
			t.Fatal("client shutdown must pause pending and new conflicts")
		}
	})
}
