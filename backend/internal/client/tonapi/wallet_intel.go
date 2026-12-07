package tonapi

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Verified TON Mainnet raw contract addresses for Telegram & Fragment collections and economy relays.
const (
	RawUsernamesCollectionAddr        = "0:80d78a35f955a14b679faa887ff4cd5bfc0f43b4a4eea2a7e6927f3701b273c2"
	RawAnonymousNumbersCollectionAddr = "0:0e41dc1dc3c9067ed24248580e12b3359818d83dee0304fabcf80845eafafdb2"
	RawTonDNSCollectionAddr           = "0:b774d95eb20543f186c06b371ab88ad704f7e256130caf96189368a7d0cb6ccf"

	// Official Fragment / Telegram on-chain economy relay contracts (verified on TON Mainnet)
	FragmentStarsContractRaw            = "0:852443f8599fe6a5da34fe43049ac4e0beb3071bb2bfb56635ea9421287c283a"
	FragmentPremiumAuctionContractRaw   = "0:408da3b28b6c065a593e10391269baaa9c5f8caebc0c69d9f0aabbab2a99256b"
	FragmentAdsContractRaw              = "0:5e69bec3dfc448c32a5e81b37b619810cf00db6fc41f30cc18f28b89737a8f97"
	FragmentChannelBotRewardContractRaw = "0:e6f3d8824f46b1efbab9afc684793428c55fed69b46a15a49be69a29bc49e530"
	FragmentUserRewardContractRaw       = "0:43512860d54980cf24d59868a30e679927fb1373c10964db7500edcdf690abc4"
	FragmentGiftMinterContractRaw       = "0:158136239adb15dd59df90c641f9efd312cfeb8664f218f4c3e5fce9d95e6c07"
)

// tonCRC16 computes CRC16-CCITT (XMODEM, poly 0x1021, init 0x0000) used by TON friendly addresses.
func tonCRC16(data []byte) uint16 {
	var crc uint16
	for _, b := range data {
		crc ^= uint16(b) << 8
		for i := 0; i < 8; i++ {
			if (crc & 0x8000) != 0 {
				crc = (crc << 1) ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

// RawToFriendly converts a raw TON address ("0:<64hex>" or "-1:<64hex>") into a standard
// 48-character base64url user-friendly address (UQ... when bounceable=false, EQ... when bounceable=true).
func RawToFriendly(raw string, bounceable bool) string {
	raw = strings.TrimSpace(raw)
	parts := strings.Split(raw, ":")
	if len(parts) != 2 {
		return raw
	}
	wc, err := strconv.Atoi(parts[0])
	if err != nil || wc < -128 || wc > 127 {
		return raw
	}
	hashBytes, err := hex.DecodeString(parts[1])
	if err != nil || len(hashBytes) != 32 {
		return raw
	}

	var buf [36]byte
	if bounceable {
		buf[0] = 0x11
	} else {
		buf[0] = 0x51
	}
	buf[1] = byte(int8(wc))
	copy(buf[2:34], hashBytes)
	crc := tonCRC16(buf[:34])
	buf[34] = byte(crc >> 8)
	buf[35] = byte(crc & 0xff)

	return base64.URLEncoding.EncodeToString(buf[:])
}

// NormalizeToRawAddress converts any valid user-friendly (EQ/UQ/kQ/0Q) or raw (0:/-1:) TON address
// into canonical lowercase raw form ("0:<64hex>"). Returns lowercase trimmed input if conversion fails.
func NormalizeToRawAddress(addr string) string {
	s := strings.TrimSpace(addr)
	if s == "" {
		return ""
	}
	if strings.Contains(s, ":") {
		parts := strings.Split(s, ":")
		if len(parts) == 2 && len(parts[1]) == 64 {
			return parts[0] + ":" + strings.ToLower(parts[1])
		}
		return strings.ToLower(s)
	}

	// Decode base64url or standard base64
	normalized := strings.ReplaceAll(strings.ReplaceAll(s, "+", "-"), "/", "_")
	decoded, err := base64.URLEncoding.DecodeString(normalized)
	if err != nil {
		decoded, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(normalized, "="))
		if err != nil {
			return strings.ToLower(s)
		}
	}
	if len(decoded) != 36 {
		return strings.ToLower(s)
	}
	expectedCRC := tonCRC16(decoded[:34])
	actualCRC := (uint16(decoded[34]) << 8) | uint16(decoded[35])
	if expectedCRC != actualCRC {
		return strings.ToLower(s)
	}
	wc := int(int8(decoded[1]))
	return fmt.Sprintf("%d:%s", wc, hex.EncodeToString(decoded[2:34]))
}

// AccountFullDetail models TonAPI GET /v2/accounts/{account_id}.
type AccountFullDetail struct {
	Address      string   `json:"address"`
	Balance      int64    `json:"balance"`
	LastActivity int64    `json:"last_activity"`
	Status       string   `json:"status"`
	Interfaces   []string `json:"interfaces"`
	Name         string   `json:"name"`
	IsScam       bool     `json:"is_scam"`
	Icon         string   `json:"icon"`
	MemoRequired bool     `json:"memo_required"`
	IsWallet     bool     `json:"is_wallet"`
}

// NFTPreview holds TonAPI CDN thumbnail previews for an NFT.
type NFTPreview struct {
	Resolution string `json:"resolution"`
	URL        string `json:"url"`
}

// RichNFTCollection contains collection metadata including description (critical for detecting
// official and partner Telegram Collectible Gift collections).
type RichNFTCollection struct {
	Address     string `json:"address"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// RichNFTMetadata holds flexible metadata fields returned by TonAPI /accounts/{id}/nfts.
type RichNFTMetadata struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Image       string         `json:"image"`
	Attributes  []NFTAttribute `json:"attributes"`
}

// RichNFTItem models a full NFT item returned by GET /v2/accounts/{id}/nfts.
type RichNFTItem struct {
	Address    string            `json:"address"`
	Index      json.RawMessage   `json:"index"`
	Verified   bool              `json:"verified"`
	Trust      string            `json:"trust"`
	Collection RichNFTCollection `json:"collection"`
	Owner      struct {
		Address string `json:"address"`
		Name    string `json:"name"`
	} `json:"owner"`
	Sale     *NFTSale        `json:"sale"`
	DNS      string          `json:"dns"`
	Metadata RichNFTMetadata `json:"metadata"`
	Previews []NFTPreview    `json:"previews"`
}

// BestPreviewURL returns the highest-quality non-empty preview image URL for the NFT.
func (item RichNFTItem) BestPreviewURL() string {
	// Prefer 500x500 or 1500x1500 preview over raw SVG/large original
	var best500, best1500, fallback string
	for _, p := range item.Previews {
		if p.URL == "" {
			continue
		}
		if fallback == "" {
			fallback = p.URL
		}
		switch p.Resolution {
		case "500x500":
			best500 = p.URL
		case "1500x1500":
			best1500 = p.URL
		}
	}
	if best500 != "" {
		return best500
	}
	if best1500 != "" {
		return best1500
	}
	if item.Metadata.Image != "" {
		return item.Metadata.Image
	}
	return fallback
}

// IndexInt safely parses TonAPI's numeric or big-integer string index field.
func (item RichNFTItem) IndexInt() int64 {
	raw := strings.TrimSpace(string(item.Index))
	raw = strings.Trim(raw, `"`)
	if raw == "" {
		return 0
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

type richNFTItemsResponse struct {
	Items []RichNFTItem `json:"nft_items"`
}

// JettonBalanceItem models an entry in GET /v2/accounts/{id}/jettons?currencies=usd.
type JettonBalanceItem struct {
	Balance string `json:"balance"`
	Price   struct {
		Prices  map[string]float64 `json:"prices"`
		Diff24h map[string]string  `json:"diff_24h"`
	} `json:"price"`
	Jetton struct {
		Address      string `json:"address"`
		Name         string `json:"name"`
		Symbol       string `json:"symbol"`
		Decimals     int    `json:"decimals"`
		Image        string `json:"image"`
		Verification string `json:"verification"` // whitelist | graylist | blacklist | none
		Score        int    `json:"score"`
	} `json:"jetton"`
}

type jettonsResponse struct {
	Balances []JettonBalanceItem `json:"balances"`
}

// StakingPoolInfo models an entry in GET /v2/staking/nominators/{id}/pools.
type StakingPoolInfo struct {
	Pool            string `json:"pool"`
	Amount          int64  `json:"amount"`
	PendingDeposit  int64  `json:"pending_deposit"`
	PendingWithdraw int64  `json:"pending_withdraw"`
	ReadyWithdraw   int64  `json:"ready_withdraw"`
}

type stakingPoolsResponse struct {
	Pools []StakingPoolInfo `json:"pools"`
}

type dnsBackresolveResponse struct {
	Domains []string `json:"domains"`
}

// EventAccountRef models sender/recipient references inside TonAPI event actions.
type EventAccountRef struct {
	Address  string `json:"address"`
	Name     string `json:"name"`
	IsScam   bool   `json:"is_scam"`
	IsWallet bool   `json:"is_wallet"`
}

// WalletAccountEventAction models an individual typed action inside a TonAPI account event.
type WalletAccountEventAction struct {
	Type   string `json:"type"`
	Status string `json:"status"`

	SimplePreview struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Value       string `json:"value"`
	} `json:"simple_preview"`

	TonTransfer *struct {
		Sender    EventAccountRef `json:"sender"`
		Recipient EventAccountRef `json:"recipient"`
		Amount    int64           `json:"amount"`
		Comment   string          `json:"comment"`
	} `json:"TonTransfer,omitempty"`

	JettonTransfer *struct {
		Sender    EventAccountRef `json:"sender"`
		Recipient EventAccountRef `json:"recipient"`
		Amount    string          `json:"amount"`
		Comment   string          `json:"comment"`
		Jetton    struct {
			Address  string `json:"address"`
			Name     string `json:"name"`
			Symbol   string `json:"symbol"`
			Decimals int    `json:"decimals"`
		} `json:"jetton"`
	} `json:"JettonTransfer,omitempty"`

	NftItemTransfer *struct {
		Sender    *EventAccountRef `json:"sender"`
		Recipient *EventAccountRef `json:"recipient"`
		NFT       string           `json:"nft"`
		Comment   string           `json:"comment"`
	} `json:"NftItemTransfer,omitempty"`

	NftPurchase *struct {
		AuctionType string          `json:"auction_type"`
		Amount      Price           `json:"amount"`
		Buyer       EventAccountRef `json:"buyer"`
		Seller      EventAccountRef `json:"seller"`
		NFT         struct {
			Address    string `json:"address"`
			DNS        string `json:"dns"`
			Collection struct {
				Address string `json:"address"`
				Name    string `json:"name"`
			} `json:"collection"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		} `json:"nft"`
	} `json:"NftPurchase,omitempty"`

	AuctionBid *struct {
		AuctionType string          `json:"auction_type"`
		Amount      Price           `json:"amount"`
		Bidder      EventAccountRef `json:"bidder"`
		Auction     EventAccountRef `json:"auction"`
		NFT         *struct {
			Address  string `json:"address"`
			DNS      string `json:"dns"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		} `json:"nft,omitempty"`
	} `json:"AuctionBid,omitempty"`

	JettonSwap *struct {
		Dex       string `json:"dex"`
		AmountIn  string `json:"amount_in"`
		AmountOut string `json:"amount_out"`
		TonIn     int64  `json:"ton_in"`
		TonOut    int64  `json:"ton_out"`
	} `json:"JettonSwap,omitempty"`

	DepositStake *struct {
		Amount int64           `json:"amount"`
		Staker EventAccountRef `json:"staker"`
		Pool   EventAccountRef `json:"pool"`
	} `json:"DepositStake,omitempty"`

	WithdrawStake *struct {
		Amount int64           `json:"amount"`
		Staker EventAccountRef `json:"staker"`
		Pool   EventAccountRef `json:"pool"`
	} `json:"WithdrawStake,omitempty"`

	SmartContractExec *struct {
		Executor   EventAccountRef `json:"executor"`
		Contract   EventAccountRef `json:"contract"`
		TonAttached int64          `json:"ton_attached"`
		Operation  string          `json:"operation"`
	} `json:"SmartContractExec,omitempty"`
}

// WalletAccountEvent models a single high-level event from GET /v2/accounts/{id}/events.
type WalletAccountEvent struct {
	EventID    string                     `json:"event_id"`
	Timestamp  int64                      `json:"timestamp"`
	LT         int64                      `json:"lt"`
	InProgress bool                       `json:"in_progress"`
	IsScam     bool                       `json:"is_scam"`
	Extra      int64                      `json:"extra"`
	Actions    []WalletAccountEventAction `json:"actions"`
}

type walletAccountEventsResponse struct {
	Events   []WalletAccountEvent `json:"events"`
	NextFrom int64                `json:"next_from"`
}

// GetAccountFullDetail fetches full account profile including name, icon, interfaces, status, and balance.
func (c *Client) GetAccountFullDetail(ctx context.Context, address string) (*AccountFullDetail, error) {
	if !IsValidTONAddress(address) {
		return nil, fmt.Errorf("invalid TON address: %s", address)
	}
	endpoint := fmt.Sprintf("%s/accounts/%s", c.BaseURL, url.PathEscape(address))
	resp, err := c.doRequest(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return &AccountFullDetail{
			Address:    NormalizeToRawAddress(address),
			Status:     "nonexist",
			Interfaces: []string{},
		}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tonapi account detail error: %s", resp.Status)
	}

	var detail AccountFullDetail
	if err := json.NewDecoder(resp.Body).Decode(&detail); err != nil {
		return nil, err
	}
	if detail.Interfaces == nil {
		detail.Interfaces = []string{}
	}
	return &detail, nil
}

// GetAccountDNSBackresolve returns reverse-resolved domains (.t.me / .ton) bound to this wallet.
// HTTP 404 is treated as an empty list.
func (c *Client) GetAccountDNSBackresolve(ctx context.Context, address string) ([]string, error) {
	if !IsValidTONAddress(address) {
		return nil, fmt.Errorf("invalid TON address: %s", address)
	}
	endpoint := fmt.Sprintf("%s/accounts/%s/dns/backresolve", c.BaseURL, url.PathEscape(address))
	resp, err := c.doRequest(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return []string{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tonapi dns backresolve error: %s", resp.Status)
	}

	var out dnsBackresolveResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if out.Domains == nil {
		return []string{}, nil
	}
	return out.Domains, nil
}

// GetAllOwnerNFTs fetches ALL NFTs owned by an account across all collections in a single
// paginated sweep (usernames, +888 numbers, on-chain Telegram Gifts, .ton DNS, and other NFTs).
func (c *Client) GetAllOwnerNFTs(ctx context.Context, ownerAddr string, maxItems int) ([]RichNFTItem, bool, error) {
	if !IsValidTONAddress(ownerAddr) {
		return nil, false, fmt.Errorf("invalid TON address: %s", ownerAddr)
	}
	if maxItems <= 0 {
		maxItems = 500
	}
	pageSize := 250
	if maxItems < pageSize {
		pageSize = maxItems
	}

	var all []RichNFTItem
	offset := 0
	truncated := false

	for len(all) < maxItems {
		limit := pageSize
		if remaining := maxItems - len(all); remaining < limit {
			limit = remaining
		}
		endpoint := fmt.Sprintf(
			"%s/accounts/%s/nfts?limit=%d&offset=%d&indirect_ownership=false",
			c.BaseURL,
			url.PathEscape(ownerAddr),
			limit,
			offset,
		)
		resp, err := c.doRequest(ctx, endpoint)
		if err != nil {
			if len(all) > 0 {
				return all, true, nil
			}
			return nil, false, err
		}

		if resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			break
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			if len(all) > 0 {
				return all, true, nil
			}
			return nil, false, fmt.Errorf("tonapi all owner nfts error: %s", resp.Status)
		}

		var page richNFTItemsResponse
		decErr := json.NewDecoder(resp.Body).Decode(&page)
		resp.Body.Close()
		if decErr != nil {
			if len(all) > 0 {
				return all, true, nil
			}
			return nil, false, decErr
		}

		if len(page.Items) == 0 {
			break
		}
		all = append(all, page.Items...)
		if len(page.Items) < limit {
			break
		}
		offset += limit
		if len(all) >= maxItems {
			truncated = true
			break
		}
	}

	return all, truncated, nil
}

// GetOwnerJettons fetches all Jetton balances with live USD prices.
func (c *Client) GetOwnerJettons(ctx context.Context, ownerAddr string) ([]JettonBalanceItem, error) {
	if !IsValidTONAddress(ownerAddr) {
		return nil, fmt.Errorf("invalid TON address: %s", ownerAddr)
	}
	endpoint := fmt.Sprintf("%s/accounts/%s/jettons?currencies=usd", c.BaseURL, url.PathEscape(ownerAddr))
	resp, err := c.doRequest(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return []JettonBalanceItem{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tonapi jettons error: %s", resp.Status)
	}

	var out jettonsResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if out.Balances == nil {
		return []JettonBalanceItem{}, nil
	}
	return out.Balances, nil
}

// GetOwnerStakingPools fetches active TON staking deposits for an account.
// HTTP 404 is treated as an empty slice.
func (c *Client) GetOwnerStakingPools(ctx context.Context, ownerAddr string) ([]StakingPoolInfo, error) {
	if !IsValidTONAddress(ownerAddr) {
		return nil, fmt.Errorf("invalid TON address: %s", ownerAddr)
	}
	endpoint := fmt.Sprintf("%s/staking/nominators/%s/pools", c.BaseURL, url.PathEscape(ownerAddr))
	resp, err := c.doRequest(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return []StakingPoolInfo{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tonapi staking pools error: %s", resp.Status)
	}

	var out stakingPoolsResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if out.Pools == nil {
		return []StakingPoolInfo{}, nil
	}
	return out.Pools, nil
}

// GetAccountEventsPaginated fetches recent account events via TonAPI cursor pagination (before_lt).
// Each page fetches up to 100 events; maxPages defaults to 3 (300 events).
func (c *Client) GetAccountEventsPaginated(ctx context.Context, ownerAddr string, maxPages int) ([]WalletAccountEvent, bool, error) {
	if !IsValidTONAddress(ownerAddr) {
		return nil, false, fmt.Errorf("invalid TON address: %s", ownerAddr)
	}
	if maxPages <= 0 {
		maxPages = 3
	}
	if maxPages > 6 {
		maxPages = 6
	}

	var all []WalletAccountEvent
	var beforeLT int64
	hasMore := false

	for page := 0; page < maxPages; page++ {
		endpoint := fmt.Sprintf(
			"%s/accounts/%s/events?limit=100&subject_only=false",
			c.BaseURL,
			url.PathEscape(ownerAddr),
		)
		if beforeLT > 0 {
			endpoint += fmt.Sprintf("&before_lt=%d", beforeLT)
		}

		resp, err := c.doRequest(ctx, endpoint)
		if err != nil {
			if len(all) > 0 {
				return all, true, nil
			}
			return nil, false, err
		}

		if resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			break
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			if len(all) > 0 {
				return all, true, nil
			}
			return nil, false, fmt.Errorf("tonapi account events error: %s", resp.Status)
		}

		var evResp walletAccountEventsResponse
		decErr := json.NewDecoder(resp.Body).Decode(&evResp)
		resp.Body.Close()
		if decErr != nil {
			if len(all) > 0 {
				return all, true, nil
			}
			return nil, false, decErr
		}

		if len(evResp.Events) == 0 {
			break
		}
		all = append(all, evResp.Events...)

		if evResp.NextFrom == 0 || len(evResp.Events) < 100 {
			hasMore = false
			break
		}
		beforeLT = evResp.NextFrom
		if page == maxPages-1 {
			hasMore = true
		}
	}

	return all, hasMore, nil
}
