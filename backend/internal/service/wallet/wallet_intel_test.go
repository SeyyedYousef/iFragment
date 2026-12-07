package wallet

import (
	"testing"

	"ifragment-backend/internal/client/tonapi"
)

func TestTONAddressCodecRoundTrip(t *testing.T) {
	// Verified TON Mainnet Usernames collection raw <-> bounceable friendly address
	friendly := tonapi.RawToFriendly(tonapi.RawUsernamesCollectionAddr, true)
	if friendly != tonapi.UsernamesCollectionAddr {
		t.Fatalf("expected %s, got %s", tonapi.UsernamesCollectionAddr, friendly)
	}

	backToRaw := tonapi.NormalizeToRawAddress(tonapi.UsernamesCollectionAddr)
	if backToRaw != tonapi.RawUsernamesCollectionAddr {
		t.Fatalf("expected %s, got %s", tonapi.RawUsernamesCollectionAddr, backToRaw)
	}

	// Non-bounceable UQ round-trip
	uq := tonapi.RawToFriendly(tonapi.RawAnonymousNumbersCollectionAddr, false)
	if len(uq) != 48 || uq[:2] != "UQ" {
		t.Fatalf("expected 48-char UQ address, got %q", uq)
	}
	if got := tonapi.NormalizeToRawAddress(uq); got != tonapi.RawAnonymousNumbersCollectionAddr {
		t.Fatalf("UQ round-trip failed: expected %s, got %s", tonapi.RawAnonymousNumbersCollectionAddr, got)
	}
}

func TestParseTelegramPageHTML(t *testing.T) {
	cases := []struct {
		name           string
		username       string
		html           string
		wantRegistered bool
		wantType       string
		wantMembers    int
		wantVerified   bool
	}{
		{
			name:     "verified channel",
			username: "durov",
			html: `<div class="tgme_page_photo"><img class="tgme_page_photo_image" src="https://cdn4.telesco.pe/file/durov.jpg"></div>
			<div class="tgme_page_title"><span dir="auto">Pavel Durov</span><i class="verified-icon"></i></div>
			<div class="tgme_page_extra">10 452 300 subscribers</div>
			<div class="tgme_page_description">Founder of Telegram</div>
			<a class="tgme_action_button_new" href="tg://resolve?domain=durov">View in Telegram</a>`,
			wantRegistered: true,
			wantType:       "channel",
			wantMembers:    10452300,
			wantVerified:   true,
		},
		{
			name:     "active user",
			username: "aaac",
			html: `<div class="tgme_page_title"><span dir="auto">Alex Whale</span></div>
			<div class="tgme_page_extra">@aaac</div>
			<a class="tgme_action_button_new">Send Message</a>`,
			wantRegistered: true,
			wantType:       "user",
			wantMembers:    0,
			wantVerified:   false,
		},
		{
			name:     "active bot",
			username: "ifragmentbot",
			html: `<div class="tgme_page_title"><span dir="auto">iFragment Radar</span></div>
			<div class="tgme_page_extra">@ifragmentbot</div>
			<a class="tgme_action_button_new">Start Bot</a>`,
			wantRegistered: true,
			wantType:       "bot",
			wantMembers:    0,
			wantVerified:   false,
		},
		{
			name:     "active group",
			username: "fragmentinvestors",
			html: `<div class="tgme_page_title"><span dir="auto">Fragment Investors</span></div>
			<div class="tgme_page_extra">2 410 members, 140 online</div>
			<a class="tgme_action_button_new">View in Telegram</a>`,
			wantRegistered: true,
			wantType:       "group",
			wantMembers:    2410,
			wantVerified:   false,
		},
		{
			name:     "idle unassigned collectible",
			username: "ddzz",
			html: `<div class="tgme_page_title"></div>
			<div class="tgme_page_description">If you have Telegram, you can contact @ddzz right away.</div>`,
			wantRegistered: false,
			wantType:       "unassigned",
			wantMembers:    0,
			wantVerified:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := ParseTelegramPageHTML(tc.username, tc.html)
			if st.IsRegistered != tc.wantRegistered {
				t.Errorf("IsRegistered: got %v, want %v", st.IsRegistered, tc.wantRegistered)
			}
			if st.EntityType != tc.wantType {
				t.Errorf("EntityType: got %s, want %s", st.EntityType, tc.wantType)
			}
			if st.MembersCount != tc.wantMembers {
				t.Errorf("MembersCount: got %d, want %d", st.MembersCount, tc.wantMembers)
			}
			if st.IsVerified != tc.wantVerified {
				t.Errorf("IsVerified: got %v, want %v", st.IsVerified, tc.wantVerified)
			}
		})
	}
}

func TestDecodeWalletEventsTelegramEconomy(t *testing.T) {
	walletRaw := "0:1111111111111111111111111111111111111111111111111111111111111111"

	mkTransfer := func(evID string, ts int64, sender, recip string, nano int64, comment string, scam bool) tonapi.WalletAccountEvent {
		act := tonapi.WalletAccountEventAction{Type: "TonTransfer", Status: "ok"}
		act.TonTransfer = &struct {
			Sender    tonapi.EventAccountRef `json:"sender"`
			Recipient tonapi.EventAccountRef `json:"recipient"`
			Amount    int64                  `json:"amount"`
			Comment   string                 `json:"comment"`
		}{
			Sender:    tonapi.EventAccountRef{Address: sender},
			Recipient: tonapi.EventAccountRef{Address: recip},
			Amount:    nano,
			Comment:   comment,
		}
		return tonapi.WalletAccountEvent{
			EventID:   evID,
			Timestamp: ts,
			IsScam:    scam,
			Actions:   []tonapi.WalletAccountEventAction{act},
		}
	}

	events := []tonapi.WalletAccountEvent{
		mkTransfer("e1", 1760000100, walletRaw, tonapi.FragmentStarsContractRaw, 2_500_000_000, "1,300 Telegram Stars\n\nRef#ABC123", false),
		mkTransfer("e2", 1760000200, walletRaw, tonapi.FragmentStarsContractRaw, 500_000_000, "200 Telegram Stars\n\nRef#DEF456", false),
		mkTransfer("e3", 1760000300, walletRaw, tonapi.FragmentPremiumAuctionContractRaw, 4_000_000_000, "Telegram Premium for 3 months\n\nRef#PREM3", false),
		mkTransfer("e4", 1760000400, walletRaw, tonapi.FragmentPremiumAuctionContractRaw, 10_000_000_000, "Telegram Premium for 1 year\n\nRef#PREM12", false),
		mkTransfer("e5", 1760000500, walletRaw, tonapi.FragmentAdsContractRaw, 50_000_000_000, "Telegram Ad account top up\n\nRef#ADS1", false),
		mkTransfer("e6", 1760000600, tonapi.FragmentChannelBotRewardContractRaw, walletRaw, 120_000_000_000, "Reward from Telegram channel\n\nRef#CHAN1", false),
		mkTransfer("e7", 1760000700, tonapi.FragmentChannelBotRewardContractRaw, walletRaw, 35_000_000_000, "Reward from Telegram bot\n\nRef#BOT1", false),
		mkTransfer("e8", 1760000800, tonapi.FragmentPremiumAuctionContractRaw, walletRaw, 250_000_000_000, "Auction proceeds for news.t.me minus conversion fee and royalties.", false),
		mkTransfer("e9", 1760000900, walletRaw, tonapi.FragmentStarsContractRaw, 1_000_000_000, "99999 Telegram Stars", true), // scam event MUST be filtered!
	}

	econ, act, timeline := DecodeWalletEvents(events, walletRaw, 3.0, false)

	if econ.Stars.TotalStars != 1500 || econ.Stars.PurchaseCount != 2 || econ.Stars.TotalTON != 3.0 {
		t.Fatalf("unexpected stars summary: %+v", econ.Stars)
	}
	if econ.Premium.PurchaseCount != 2 || econ.Premium.TotalMonths != 15 || econ.Premium.Count3Months != 1 || econ.Premium.Count12Months != 1 {
		t.Fatalf("unexpected premium summary: %+v", econ.Premium)
	}
	if econ.Ads.TopupCount != 1 || econ.Ads.TotalTON != 50.0 {
		t.Fatalf("unexpected ads summary: %+v", econ.Ads)
	}
	if econ.CreatorRevenue.TotalCount != 2 || econ.CreatorRevenue.ChannelTON != 120.0 || econ.CreatorRevenue.BotTON != 35.0 {
		t.Fatalf("unexpected creator revenue: %+v", econ.CreatorRevenue)
	}
	if econ.FragmentTrading.AuctionSalesCount != 1 || econ.FragmentTrading.AuctionSalesTON != 250.0 || len(econ.FragmentTrading.SoldAssets) != 1 || econ.FragmentTrading.SoldAssets[0].Asset != "news.t.me" {
		t.Fatalf("unexpected fragment trading: %+v", econ.FragmentTrading)
	}
	if act.ScamEventsFiltered != 1 {
		t.Fatalf("expected 1 scam event filtered, got %d", act.ScamEventsFiltered)
	}
	if len(timeline) != 8 {
		t.Fatalf("expected 8 timeline items, got %d", len(timeline))
	}
}

func TestIsTelegramCollectibleGiftNFT(t *testing.T) {
	snoopGift := tonapi.RichNFTItem{
		Verified: true,
		Collection: tonapi.RichNFTCollection{
			Name:        "Snoop Cigars",
			Description: "Snoop Cigars by Snoop Dogg. Owners of these items can showcase them in the Gifts section of their Telegram account.",
		},
	}
	if !isTelegramCollectibleGiftNFT(snoopGift) {
		t.Fatal("expected partner Telegram collectible gift to be recognized")
	}

	randomNFT := tonapi.RichNFTItem{
		Verified: true,
		Collection: tonapi.RichNFTCollection{
			Name:        "TON Diamonds",
			Description: "Digital art diamonds on TON blockchain.",
		},
	}
	if isTelegramCollectibleGiftNFT(randomNFT) {
		t.Fatal("ordinary TON NFT must not be misclassified as a Telegram Gift")
	}
}
