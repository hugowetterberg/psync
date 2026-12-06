package appui

import (
	"context"
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
	"github.com/hugowetterberg/psync/internal/app"
	localv1 "github.com/hugowetterberg/psync/internal/gen/psync/local/v1"
)

type peersView struct {
	u    *UI
	item *container.TabItem
	list *picker[*localv1.Peer]

	detail     *widget.Label
	grantAdmin *widget.Check
	accept     *widget.Button
	forget     *widget.Button
	grant      *widget.Button
	revoke     *widget.Button

	addresses   *widget.Entry
	probeResult *widget.Label
	approve     *widget.Button
	probed      *localv1.ProbePeerResponse
	probedAddrs []string
}

func newPeersView(u *UI) *peersView {
	v := peersView{u: u, detail: widget.NewLabel("Select a peer.")}
	v.detail.Wrapping = fyne.TextWrapWord

	v.list = newPicker(func(p *localv1.Peer) string {
		line := fmt.Sprintf("%s (%s) — %s", nameOr(p.GetName(), "unnamed"), shortID(p.GetId()), peerState(p))
		if p.GetAdmin() {
			line += ", admin"
		}

		return line
	}, (*localv1.Peer).GetId, func(p *localv1.Peer, ok bool) { v.show(p, ok) })

	v.grantAdmin = widget.NewCheck("Also let it administer this machine", nil)

	v.accept = widget.NewButton("Accept…", func() {
		p, ok := v.list.Selected()
		if !ok {
			return
		}

		grant := v.grantAdmin.Checked

		u.act(func(ctx context.Context, s *app.Session) error {
			_, err := s.AcceptPeer(ctx, p, grant, u.Confirm)

			return err //nolint:wrapcheck // described by app.Describe
		})
	})

	v.forget = widget.NewButton("Forget", func() {
		p, ok := v.list.Selected()
		if !ok {
			return
		}

		u.act(func(ctx context.Context, s *app.Session) error { return s.ForgetPeer(ctx, p.GetId()) })
	})

	v.grant = widget.NewButton("Grant admin…", func() {
		p, ok := v.list.Selected()
		if !ok {
			return
		}

		u.act(func(ctx context.Context, s *app.Session) error { return s.GrantAdmin(ctx, p, u.Confirm) })
	})

	v.revoke = widget.NewButton("Revoke admin", func() {
		p, ok := v.list.Selected()
		if !ok {
			return
		}

		u.act(func(ctx context.Context, s *app.Session) error { return s.RevokeAdmin(ctx, p.GetId()) })
	})

	v.addresses = widget.NewEntry()
	v.addresses.SetPlaceHolder("Addresses, separated by spaces: 192.168.1.20:8486 host.tailnet.ts.net:8486")

	v.probeResult = widget.NewLabel("")
	v.probeResult.Wrapping = fyne.TextWrapWord

	find := widget.NewButton("Find", func() {
		addrs := strings.Fields(v.addresses.Text)
		if len(addrs) == 0 {
			return
		}

		u.Go(func() { v.probe(addrs) })
	})

	v.approve = widget.NewButton("Approve…", func() {
		probed, addrs := v.probed, v.probedAddrs
		if probed == nil {
			return
		}

		grant := v.grantAdmin.Checked

		u.act(func(ctx context.Context, s *app.Session) error {
			_, err := s.AddPeer(ctx, addrs, probed.GetId(), grant, u.Confirm)
			if err == nil {
				v.u.do(v.clearProbe)
			}

			return err //nolint:wrapcheck // described by app.Describe
		})
	})

	v.show(nil, false)
	v.clearProbe()

	add := widget.NewCard("Add a peer", "Its fingerprint is shown before it is pinned.",
		container.NewVBox(
			container.NewBorder(nil, nil, nil, find, v.addresses),
			v.probeResult,
			v.approve,
		))

	right := container.NewVBox(
		v.detail,
		v.grantAdmin,
		container.NewHBox(v.accept, v.forget, v.grant, v.revoke),
		add,
	)

	split := container.NewHSplit(v.list.List, container.NewVScroll(right))
	split.Offset = 0.4

	v.item = container.NewTabItem(TabPeers, split)

	return &v
}

func (v *peersView) tab() *container.TabItem { return v.item }

func (v *peersView) load(ctx context.Context, s *app.Session) (func(), error) {
	peers, _, err := s.Peers(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // described by app.Describe
	}

	remote := s.Target().Remote()

	return func() {
		// Admin is granted only on the machine itself.
		if remote {
			v.grantAdmin.SetChecked(false)
			v.grantAdmin.Disable()
		} else {
			v.grantAdmin.Enable()
		}

		v.list.set(peers)

		p, ok := v.list.Selected()
		v.show(p, ok)
	}, nil
}

func (v *peersView) show(p *localv1.Peer, ok bool) {
	remote := v.u.Target().Remote()

	if !ok {
		v.detail.SetText("Select a peer.")

		for _, b := range []*widget.Button{v.accept, v.forget, v.grant, v.revoke} {
			b.Disable()
		}

		return
	}

	addrs := strings.Join(p.GetAddresses(), ", ")
	if addrs == "" {
		addrs = "none known"
	}

	text := fmt.Sprintf("%s\nFingerprint: %s\nState: %s\nAddresses: %s\nLast seen: %s",
		nameOr(p.GetName(), "unnamed"), p.GetId(), peerState(p), addrs, when(p.GetLastSeen().AsTime()))

	if p.GetNeedsUpgrade() {
		text += fmt.Sprintf("\nNeeds an upgrade: it speaks protocol %d–%d", p.GetProtocolMin(), p.GetProtocolMax())
	}

	if p.GetLastError() != "" {
		text += "\nLast error: " + p.GetLastError()
	}

	v.detail.SetText(text)

	enable(v.accept, p.GetState() == localv1.PeerState_PEER_STATE_PENDING)
	enable(v.forget, true)
	enable(v.grant, !remote && !p.GetAdmin() && p.GetState() == localv1.PeerState_PEER_STATE_PAIRED)
	enable(v.revoke, !remote && p.GetAdmin())
}

func (v *peersView) probe(addrs []string) {
	ctx, cancel := context.WithTimeout(v.u.ctx, callTimeout)
	defer cancel()

	res, err := v.u.session().ProbePeer(ctx, addrs)

	v.u.do(func() {
		if err != nil {
			v.clearProbe()
			v.probeResult.SetText(app.Describe(err))

			return
		}

		v.probed, v.probedAddrs = res, addrs
		v.probeResult.SetText(fmt.Sprintf("Found at %s, with the fingerprint\n%s\n"+
			"Compare it with psync peer list on that machine before approving.",
			res.GetAddress(), res.GetId()))
		v.approve.Enable()
	})
}

func (v *peersView) clearProbe() {
	v.probed, v.probedAddrs = nil, nil
	v.probeResult.SetText("")
	v.approve.Disable()
}

func peerState(p *localv1.Peer) string {
	switch p.GetState() {
	case localv1.PeerState_PEER_STATE_PENDING:
		return "waiting for approval here"
	case localv1.PeerState_PEER_STATE_REQUESTED:
		return "waiting for approval there"
	case localv1.PeerState_PEER_STATE_PAIRED:
		return "paired"
	case localv1.PeerState_PEER_STATE_UNSPECIFIED:
	}

	return "unknown"
}

func nameOr(name, fallback string) string {
	if name == "" {
		return fallback
	}

	return name
}

func enable(b *widget.Button, on bool) {
	if on {
		b.Enable()
	} else {
		b.Disable()
	}
}
