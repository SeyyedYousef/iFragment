package wallet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"ifragment-backend/internal/client/tonapi"
	"ifragment-backend/internal/repository"
	"ifragment-backend/internal/service/cryptoprice"
	"ifragment-backend/internal/service/gifts/traits"
	"ifragment-backend/internal/service/numbers/features"
	"ifragment-backend/internal/service/numbers/nvengine"
	"ifragment-backend/internal/service/username/avm"
)

// WalletIntelService performs deep, single-sweep on-chain intelligence for any TON wallet,
// .ton DNS domain, @username, or +888 anonymous number.
type WalletIntelService struct {
	db          *repository.Database
	cache       *repository.Cache
	tonClient   *tonapi.Client
	cryptoPrice *cryptoprice.CryptoPriceService
	giftsRepo   *repository.GiftsRepo
	nvEngine    *nvengine.ValuationEngine
	sfGroup     singleflight.Group
}

func NewWalletIntelService(
	db *repository.Database,
	cache *repository.Cache,
	tonClient *tonapi.Client,
	cryptoPrice *cryptoprice.CryptoPriceService,
) *WalletIntelService {
	var giftsRepo *repository.GiftsRepo
	if db != nil {
		giftsRepo = repository.NewGiftsRepo(db)
	}
	nvEng := nvengine.NewValuationEngine(db, cache, cryptoPrice)
	return &WalletIntelService{
		db:          db,
		cache:       cache,
		tonClient:   tonClient,
		cryptoPrice: cryptoPrice,
		giftsRepo:   giftsRepo,
		nvEngine:    nvEng,
	}
}

// ── Response DTOs ──────────────────────────────────────────────────────────

type WalletIntelResponse struct {
	Address          string                       `json:"address"`            // User-friendly non-bounceable (UQ...)
	BounceableAddr   string                       `json:"bounceable_address"` // EQ...
	RawAddress       string                       `json:"raw_address"`        // 0:<64hex>
	ResolvedFrom     string                       `json:"resolved_from,omitempty"`
	ResolvedType     string                       `json:"resolved_type"` // address | ton_dns | username | number
	Status           string                       `json:"status"`
	WalletVersion    string                       `json:"wallet_version"`
	Interfaces       []string                     `json:"interfaces"`
	IsWallet         bool                         `json:"is_wallet"`
	IsScam           bool                         `json:"is_scam"`
	LastActivityAt   string                       `json:"last_activity_at,omitempty"`
	TonUsdRate       float64                      `json:"ton_usd_rate"`
	ScannedAt        string                       `json:"scanned_at"`
	CacheHit         bool                         `json:"cache_hit"`

	// High-level Net Worth & Asset Allocation
	Summary          WalletNetWorthSummary        `json:"summary"`

	// Registered Telegram Identities ("با کدام ها در تلگرام ثبت نام کرده؟")
	TelegramIdentity WalletTelegramIdentity       `json:"telegram_identity"`

	// On-chain Security Audit (W5 lockout, plugins/extensions, scam)
	Security         *tonapi.WalletSecurityAudit  `json:"security,omitempty"`

	// Telegram & Fragment Economy Analytics (Stars, Premium, Ads, Creator Revenue, Auctions)
	TelegramEconomy  WalletTelegramEconomy        `json:"telegram_economy"`

	// Complete Holdings Inventories
	Usernames        []WalletUsernameAsset        `json:"usernames"`
	Numbers          []WalletNumberAsset          `json:"numbers"`
	Gifts            []WalletGiftAsset            `json:"gifts"`
	TonDomains       []WalletTonDomainAsset       `json:"ton_domains"`
	OtherNFTs        []WalletOtherNFTAsset        `json:"other_nfts"`
	OtherNFTGroups   []WalletNFTCollectionGroup   `json:"other_nft_groups"`
	Tokens           []WalletTokenHolding         `json:"tokens"`
	StakingPools     []WalletStakingHolding       `json:"staking_pools"`

	// Decoded Chronological Activity Feed
	Activity         WalletActivityStats          `json:"activity"`
	Timeline         []WalletTimelineEntry        `json:"timeline"`

	// Archetype Badges & Collector Profile
	CollectorTier    string                       `json:"collector_tier"` // MEGA_WHALE | WHALE | SHARK | DOLPHIN | COLLECTOR | EXPLORER
	Badges           []string                     `json:"badges"`
	SpamNFTsFiltered int                          `json:"spam_nfts_filtered"`
	SpamTokensHidden int                          `json:"spam_tokens_hidden"`
	NFTsTruncated    bool                         `json:"nfts_truncated"`
}

type WalletNetWorthSummary struct {
	TotalNetWorthTON float64 `json:"total_net_worth_ton"`
	TotalNetWorthUSD float64 `json:"total_net_worth_usd"`

	LiquidTON        float64 `json:"liquid_ton"`
	LiquidTONUSD     float64 `json:"liquid_ton_usd"`
	StakedTON        float64 `json:"staked_ton"`
	StakedTONUSD     float64 `json:"staked_ton_usd"`
	JettonsUSD       float64 `json:"jettons_usd"`
	JettonsTON       float64 `json:"jettons_ton"`

	UsernamesCount   int     `json:"usernames_count"`
	UsernamesTON     float64 `json:"usernames_ton"`
	UsernamesUSD     float64 `json:"usernames_usd"`

	NumbersCount     int     `json:"numbers_count"`
	NumbersTON       float64 `json:"numbers_ton"`
	NumbersUSD       float64 `json:"numbers_usd"`

	GiftsCount       int     `json:"gifts_count"`
	GiftsTON         float64 `json:"gifts_ton"`
	GiftsUSD         float64 `json:"gifts_usd"`

	TonDomainsCount  int     `json:"ton_domains_count"`
	OtherNFTsCount   int     `json:"other_nfts_count"`
	TotalNFTsCount   int     `json:"total_nfts_count"`
	CollectiblesTON  float64 `json:"collectibles_ton"`
	CollectiblesUSD  float64 `json:"collectibles_usd"`
	ListedForSaleCnt int     `json:"listed_for_sale_count"`
}

type WalletTelegramIdentity struct {
	PrimaryName         string                 `json:"primary_name,omitempty"`
	AvatarURL           string                 `json:"avatar_url,omitempty"`
	BackresolveDomains  []string               `json:"backresolve_domains"`
	RegisteredAccounts  []TelegramHandleStatus `json:"registered_accounts"`
	RegisteredCount     int                    `json:"registered_count"`
	IdleUsernamesCount  int                    `json:"idle_usernames_count"`
	ProbedUsernamesCnt  int                    `json:"probed_usernames_count"`
	TotalAudienceReach  int                    `json:"total_audience_reach"`
	ActiveNumbersLinks  []string               `json:"active_numbers_links"`
}

type WalletUsernameAsset struct {
	Username         string  `json:"username"`
	NFTAddress       string  `json:"nft_address"`
	Length           int     `json:"length"`
	EstimatedTON     float64 `json:"estimated_ton"`
	EstimatedUSD     float64 `json:"estimated_usd"`
	LastSaleTON      float64 `json:"last_sale_ton,omitempty"`
	OnSale           bool    `json:"on_sale"`
	SalePriceTON     float64 `json:"sale_price_ton,omitempty"`
	MarketName       string  `json:"market_name,omitempty"`
	IsPrimaryDNS     bool    `json:"is_primary_dns"`
	Probed           bool    `json:"probed"`
	IsRegistered     bool    `json:"is_registered"`
	TelegramType     string  `json:"telegram_type"` // user | channel | group | bot | unassigned | unknown
	TelegramTitle    string  `json:"telegram_title,omitempty"`
	TelegramMembers  int     `json:"telegram_members,omitempty"`
	TelegramVerified bool    `json:"telegram_verified"`
	TelegramAvatar   string  `json:"telegram_avatar,omitempty"`
	TelegramBio      string  `json:"telegram_bio,omitempty"`
	FragmentURL      string  `json:"fragment_url"`
	TelegramURL      string  `json:"telegram_url"`
}

type WalletNumberAsset struct {
	Number        string  `json:"number"`
	DisplayNumber string  `json:"display_number"`
	NFTAddress    string  `json:"nft_address"`
	IsGenesis     bool    `json:"is_genesis"`
	Tier          string  `json:"tier"`
	Club          string  `json:"club"`
	Color         string  `json:"color"`
	RarityScore   int     `json:"rarity_score"`
	GlobalRank    int     `json:"global_rank"`
	EstimatedTON  float64 `json:"estimated_ton"`
	EstimatedUSD  float64 `json:"estimated_usd"`
	OnSale        bool    `json:"on_sale"`
	SalePriceTON  float64 `json:"sale_price_ton,omitempty"`
	MarketName    string  `json:"market_name,omitempty"`
	TelegramURL   string  `json:"telegram_url"`
	FragmentURL   string  `json:"fragment_url"`
}

type WalletGiftAsset struct {
	Slug              string  `json:"slug"`
	Name              string  `json:"name"`
	CollectionName    string  `json:"collection_name"`
	ModelID           string  `json:"model_id"`
	SerialNumber      int     `json:"serial_number"`
	NFTAddress        string  `json:"nft_address"`
	ModelTrait        string  `json:"model_trait,omitempty"`
	BackdropTrait     string  `json:"backdrop_trait,omitempty"`
	SymbolTrait       string  `json:"symbol_trait,omitempty"`
	ImageURL          string  `json:"image_url,omitempty"`
	IsBlackBackdrop   bool    `json:"is_black_backdrop"`
	IsEliteSerial     bool    `json:"is_elite_serial"`
	EstimatedTON      float64 `json:"estimated_ton"`
	EstimatedUSD      float64 `json:"estimated_usd"`
	FloorTON          float64 `json:"floor_ton"`
	OnSale            bool    `json:"on_sale"`
	SalePriceTON      float64 `json:"sale_price_ton,omitempty"`
	MarketName        string  `json:"market_name,omitempty"`
	TelegramNFTURL    string  `json:"telegram_nft_url"`
}

type WalletTonDomainAsset struct {
	Domain       string  `json:"domain"`
	NFTAddress   string  `json:"nft_address"`
	OnSale       bool    `json:"on_sale"`
	SalePriceTON float64 `json:"sale_price_ton,omitempty"`
	IsPrimaryDNS bool    `json:"is_primary_dns"`
}

type WalletOtherNFTAsset struct {
	Name           string  `json:"name"`
	CollectionName string  `json:"collection_name"`
	NFTAddress     string  `json:"nft_address"`
	ImageURL       string  `json:"image_url,omitempty"`
	Verified       bool    `json:"verified"`
	OnSale         bool    `json:"on_sale"`
	SalePriceTON   float64 `json:"sale_price_ton,omitempty"`
}

type WalletNFTCollectionGroup struct {
	CollectionName string `json:"collection_name"`
	Count          int    `json:"count"`
	SampleImage    string `json:"sample_image,omitempty"`
	Verified       bool   `json:"verified"`
}

type WalletTokenHolding struct {
	Symbol       string  `json:"symbol"`
	Name         string  `json:"name"`
	Address      string  `json:"address"`
	Balance      float64 `json:"balance"`
	PriceUSD     float64 `json:"price_usd"`
	ValueUSD     float64 `json:"value_usd"`
	Diff24h      string  `json:"diff_24h,omitempty"`
	ImageURL     string  `json:"image_url,omitempty"`
	Verification string  `json:"verification"`
}

type WalletStakingHolding struct {
	PoolAddress        string  `json:"pool_address"`
	AmountTON          float64 `json:"amount_ton"`
	PendingDepositTON  float64 `json:"pending_deposit_ton"`
	PendingWithdrawTON float64 `json:"pending_withdraw_ton"`
	ReadyWithdrawTON   float64 `json:"ready_withdraw_ton"`
	TotalTON           float64 `json:"total_ton"`
	TotalUSD           float64 `json:"total_usd"`
}

type WalletTelegramEconomy struct {
	Stars           StarsEconomySummary     `json:"stars"`
	Premium         PremiumEconomySummary   `json:"premium"`
	Ads             AdsEconomySummary       `json:"ads"`
	CreatorRevenue  CreatorRevenueSummary   `json:"creator_revenue"`
	FragmentTrading FragmentTradingSummary  `json:"fragment_trading"`
	TotalSpentTON   float64                 `json:"total_spent_ton"`
	TotalSpentUSD   float64                 `json:"total_spent_usd"`
	TotalEarnedTON  float64                 `json:"total_earned_ton"`
	TotalEarnedUSD  float64                 `json:"total_earned_usd"`
}

type StarsPurchaseItem struct {
	Stars     int     `json:"stars"`
	AmountTON float64 `json:"amount_ton"`
	AmountUSD float64 `json:"amount_usd"`
	Timestamp string  `json:"timestamp"`
	RefCode   string  `json:"ref_code,omitempty"`
	EventID   string  `json:"event_id"`
}

type StarsEconomySummary struct {
	TotalStars          int                 `json:"total_stars"`
	PurchaseCount       int                 `json:"purchase_count"`
	TotalTON            float64             `json:"total_ton"`
	TotalUSD            float64             `json:"total_usd"`
	AvgStarsPerPurchase int                 `json:"avg_stars_per_purchase"`
	LastPurchaseAt      string              `json:"last_purchase_at,omitempty"`
	History             []StarsPurchaseItem `json:"history"`
}

type PremiumPurchaseItem struct {
	Months    int     `json:"months"`
	PlanLabel string  `json:"plan_label"` // 3m | 6m | 1y
	AmountTON float64 `json:"amount_ton"`
	AmountUSD float64 `json:"amount_usd"`
	Timestamp string  `json:"timestamp"`
	RefCode   string  `json:"ref_code,omitempty"`
	EventID   string  `json:"event_id"`
}

type PremiumEconomySummary struct {
	PurchaseCount  int                   `json:"purchase_count"`
	TotalMonths    int                   `json:"total_months"`
	Count3Months   int                   `json:"count_3m"`
	Count6Months   int                   `json:"count_6m"`
	Count12Months  int                   `json:"count_12m"`
	TotalTON       float64               `json:"total_ton"`
	TotalUSD       float64               `json:"total_usd"`
	LastPurchaseAt string                `json:"last_purchase_at,omitempty"`
	History        []PremiumPurchaseItem `json:"history"`
}

type AdsTopupItem struct {
	AmountTON float64 `json:"amount_ton"`
	AmountUSD float64 `json:"amount_usd"`
	Timestamp string  `json:"timestamp"`
	RefCode   string  `json:"ref_code,omitempty"`
	EventID   string  `json:"event_id"`
}

type AdsEconomySummary struct {
	TopupCount      int            `json:"topup_count"`
	TotalTON        float64        `json:"total_ton"`
	TotalUSD        float64        `json:"total_usd"`
	LargestTopupTON float64        `json:"largest_topup_ton"`
	LastTopupAt     string         `json:"last_topup_at,omitempty"`
	History         []AdsTopupItem `json:"history"`
}

type CreatorPayoutItem struct {
	Source    string  `json:"source"` // channel | bot | user
	AmountTON float64 `json:"amount_ton"`
	AmountUSD float64 `json:"amount_usd"`
	Timestamp string  `json:"timestamp"`
	RefCode   string  `json:"ref_code,omitempty"`
	EventID   string  `json:"event_id"`
}

type CreatorRevenueSummary struct {
	TotalCount      int                 `json:"total_count"`
	TotalTON        float64             `json:"total_ton"`
	TotalUSD        float64             `json:"total_usd"`
	ChannelCount    int                 `json:"channel_count"`
	ChannelTON      float64             `json:"channel_ton"`
	BotCount        int                 `json:"bot_count"`
	BotTON          float64             `json:"bot_ton"`
	UserRewardCount int                 `json:"user_reward_count"`
	UserRewardTON   float64             `json:"user_reward_ton"`
	LastPayoutAt    string              `json:"last_payout_at,omitempty"`
	History         []CreatorPayoutItem `json:"history"`
}

type FragmentSoldAssetItem struct {
	Asset     string  `json:"asset"`
	AmountTON float64 `json:"amount_ton"`
	AmountUSD float64 `json:"amount_usd"`
	Timestamp string  `json:"timestamp"`
	EventID   string  `json:"event_id"`
}

type FragmentTradingSummary struct {
	AuctionSalesCount int                     `json:"auction_sales_count"`
	AuctionSalesTON   float64                 `json:"auction_sales_ton"`
	AuctionBidsCount  int                     `json:"auction_bids_count"`
	AuctionBidsTON    float64                 `json:"auction_bids_ton"`
	NFTBuysCount      int                     `json:"nft_buys_count"`
	NFTBuysTON        float64                 `json:"nft_buys_ton"`
	NFTSellsCount     int                     `json:"nft_sells_count"`
	NFTSellsTON       float64                 `json:"nft_sells_ton"`
	GiftMintsCount    int                     `json:"gift_mints_count"`
	GiftMintsTON      float64                 `json:"gift_mints_ton"`
	SoldAssets        []FragmentSoldAssetItem `json:"sold_assets"`
}

type WalletActivityStats struct {
	EventsScanned      int     `json:"events_scanned"`
	HasMoreEvents      bool    `json:"has_more_events"`
	ActiveDays         int     `json:"active_days"`
	OldestEventAt      string  `json:"oldest_event_at,omitempty"`
	NewestEventAt      string  `json:"newest_event_at,omitempty"`
	TONInflow          float64 `json:"ton_inflow"`
	TONOutflow         float64 `json:"ton_outflow"`
	TONNetFlow         float64 `json:"ton_net_flow"`
	SwapsCount         int     `json:"swaps_count"`
	StakeOpsCount      int     `json:"stake_ops_count"`
	NFTTransfersCount  int     `json:"nft_transfers_count"`
	ScamEventsFiltered int     `json:"scam_events_filtered"`
}

type WalletTimelineEntry struct {
	EventID   string  `json:"event_id"`
	Category  string  `json:"category"` // stars | premium | ads | creator_reward | auction_sale | auction_bid | nft_purchase | gift_mint | swap | stake | nft_transfer | ton_transfer
	Direction string  `json:"direction"` // in | out | neutral
	Title     string  `json:"title"`
	Subtitle  string  `json:"subtitle,omitempty"`
	AmountTON float64 `json:"amount_ton,omitempty"`
	AmountUSD float64 `json:"amount_usd,omitempty"`
	Timestamp string  `json:"timestamp"`
}

// ── Regex Decoders for Official Fragment & Telegram On-Chain Memos ─────────

var (
	reStarsComment   = regexp.MustCompile(`(?i)(\d[\d,]*)\s+telegram\s+stars`)
	rePremiumComment = regexp.MustCompile(`(?i)telegram\s+premium\s+for\s+(\d+)\s*(month|months|year|years)`)
	reAdsComment     = regexp.MustCompile(`(?i)telegram\s+ad\s+account\s+top\s*up`)
	reRewardComment  = regexp.MustCompile(`(?i)reward\s+from\s+telegram\s+(channel|bot|user)`)
	reProceedsAsset  = regexp.MustCompile(`(?i)auction\s+proceeds\s+for\s+([^\s,]+(?:\.t\.me)?)`)
	reRefCode        = regexp.MustCompile(`(?i)Ref#([A-Za-z0-9_-]+)`)
	reGiftSerial     = regexp.MustCompile(`#(\d+)\s*$`)
	reNonAlnum       = regexp.MustCompile(`[^a-zA-Z0-9]+`)
)

// ── Public Entrypoint ──────────────────────────────────────────────────────

// GetWalletIntelligence resolves any input (TON address, .ton DNS, @username, or +888 number)
// and computes a complete institutional-grade X-Ray intelligence report.
func (s *WalletIntelService) GetWalletIntelligence(ctx context.Context, rawTarget string) (*WalletIntelResponse, error) {
	target := strings.TrimSpace(rawTarget)
	if target == "" {
		return nil, errors.New("wallet address, .ton domain, @username, or +888 number is required")
	}
	if s.tonClient == nil {
		return nil, errors.New("TonAPI client is not initialized")
	}

	// 1. Resolve input target to canonical raw TON address
	rawAddr, resolvedFrom, resolvedType, err := s.resolveTargetToWallet(ctx, target)
	if err != nil {
		return nil, err
	}

	cacheKey := fmt.Sprintf("wallet:intel:v1:%s", rawAddr)
	if s.cache != nil && s.cache.Client != nil {
		if cached, cErr := s.cache.Client.Get(ctx, cacheKey).Result(); cErr == nil && cached != "" {
			var out WalletIntelResponse
			if json.Unmarshal([]byte(cached), &out) == nil && out.RawAddress != "" {
				out.CacheHit = true
				if resolvedFrom != "" && out.ResolvedFrom == "" {
					out.ResolvedFrom = resolvedFrom
					out.ResolvedType = resolvedType
				}
				return &out, nil
			}
		}
	}

	val, err, _ := s.sfGroup.Do(rawAddr, func() (interface{}, error) {
		return s.computeWalletIntelligence(ctx, rawAddr, resolvedFrom, resolvedType, cacheKey)
	})
	if err != nil {
		return nil, err
	}
	res := val.(*WalletIntelResponse)
	return res, nil
}

func (s *WalletIntelService) resolveTargetToWallet(ctx context.Context, rawInput string) (rawAddr, resolvedFrom, resolvedType string, err error) {
	clean := strings.TrimSpace(rawInput)
	// Strip URL prefixes if user pasted tonviewer / fragment / t.me link
	lower := strings.ToLower(clean)
	for _, prefix := range []string{
		"https://tonviewer.com/", "http://tonviewer.com/", "tonviewer.com/",
		"https://tonscan.org/address/", "tonscan.org/address/",
		"https://getgems.io/user/", "getgems.io/user/",
	} {
		if strings.HasPrefix(lower, prefix) {
			clean = strings.Trim(clean[len(prefix):], "/")
			if idx := strings.IndexAny(clean, "?#/"); idx != -1 {
				clean = clean[:idx]
			}
			lower = strings.ToLower(clean)
			break
		}
	}

	// Case A: Direct TON Address
	if tonapi.IsValidTONAddress(clean) {
		return tonapi.NormalizeToRawAddress(clean), "", "address", nil
	}

	// Case B: .ton DNS Domain
	if strings.HasSuffix(lower, ".ton") && !strings.Contains(lower, " ") {
		dnsRes, dnsErr := s.tonClient.ResolveDNS(ctx, lower)
		if dnsErr == nil && dnsRes != nil && dnsRes.Wallet.Address != "" {
			return tonapi.NormalizeToRawAddress(dnsRes.Wallet.Address), lower, "ton_dns", nil
		}
		// Fallback: check the NFT owner of the .ton domain itself
		nftItem, nftErr := s.tonClient.GetNFTItem(ctx, lower)
		if nftErr == nil && nftItem != nil && nftItem.Owner.Address != "" {
			return tonapi.NormalizeToRawAddress(nftItem.Owner.Address), lower, "ton_dns", nil
		}
		return "", "", "", fmt.Errorf("could not resolve TON DNS domain: %s", clean)
	}

	// Case C: +888 Anonymous Number
	if normNum, numErr := features.NormalizeNumber(clean); numErr == nil && normNum != "" {
		if s.db != nil && s.db.Pool != nil {
			var owner string
			qErr := s.db.Pool.QueryRow(ctx, `SELECT owner_address FROM number_features WHERE number = $1 AND owner_address != '' LIMIT 1`, normNum).Scan(&owner)
			if qErr == nil && tonapi.IsValidTONAddress(owner) {
				return tonapi.NormalizeToRawAddress(owner), features.FormatDisplayNumber(normNum), "number", nil
			}
			qErr = s.db.Pool.QueryRow(ctx, `SELECT buyer_address FROM number_sales WHERE number = $1 AND buyer_address != '' ORDER BY sale_date DESC LIMIT 1`, normNum).Scan(&owner)
			if qErr == nil && tonapi.IsValidTONAddress(owner) {
				return tonapi.NormalizeToRawAddress(owner), features.FormatDisplayNumber(normNum), "number", nil
			}
		}
		return "", "", "", fmt.Errorf("owner wallet not indexed for anonymous number %s — enter the owner's TON address or .t.me username", features.FormatDisplayNumber(normNum))
	}

	// Case D: Telegram @username / *.t.me / t.me/<handle>
	handle := clean
	if strings.HasPrefix(lower, "https://t.me/") || strings.HasPrefix(lower, "http://t.me/") || strings.HasPrefix(lower, "t.me/") {
		handle = strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(lower, "https://t.me/"), "http://t.me/"), "t.me/")
		handle = strings.Split(strings.Trim(handle, "/"), "/")[0]
	}
	handle = strings.TrimPrefix(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(handle)), ".t.me"), "@")
	if len(handle) >= 4 && len(handle) <= 32 {
		// 1. Try Telemint NFT owner for <handle>.t.me
		if nftItem, nftErr := s.tonClient.GetNFTByDNS(ctx, handle); nftErr == nil && nftItem != nil && nftItem.Owner.Address != "" {
			return tonapi.NormalizeToRawAddress(nftItem.Owner.Address), "@" + handle, "username", nil
		}
		// 2. Fallback: TON DNS resolve <handle>.t.me
		if dnsRes, dnsErr := s.tonClient.ResolveDNS(ctx, handle+".t.me"); dnsErr == nil && dnsRes != nil && dnsRes.Wallet.Address != "" {
			return tonapi.NormalizeToRawAddress(dnsRes.Wallet.Address), "@" + handle, "username", nil
		}
		return "", "", "", fmt.Errorf("@%s is not an on-chain Fragment collectible username or has no bound TON wallet", handle)
	}

	return "", "", "", fmt.Errorf("invalid target: enter a TON address (UQ.../EQ...), .ton domain, @username, or +888 number")
}

func (s *WalletIntelService) getTonUsdRate(ctx context.Context) float64 {
	if s.cryptoPrice != nil {
		if r, ok := s.cryptoPrice.GetFloatPrice("the-open-network"); ok && r > 0 {
			return r
		}
	}
	if s.tonClient != nil {
		rCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		defer cancel()
		if r, err := s.tonClient.GetTONRates(rCtx); err == nil && r > 0 {
			return r
		}
	}
	return 2.50
}

func (s *WalletIntelService) computeWalletIntelligence(
	ctx context.Context,
	rawAddr, resolvedFrom, resolvedType, cacheKey string,
) (*WalletIntelResponse, error) {
	scanCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()

	var (
		accountDetail   *tonapi.AccountFullDetail
		accountErr      error
		securityAudit   *tonapi.WalletSecurityAudit
		backresolve     []string
		allNFTs         []tonapi.RichNFTItem
		nftsTruncated   bool
		jettons         []tonapi.JettonBalanceItem
		stakingPools    []tonapi.StakingPoolInfo
		events          []tonapi.WalletAccountEvent
		hasMoreEvents   bool
		tonUsdRate      float64
		giftFloorMap    map[string]float64
		wg              sync.WaitGroup
	)

	// Run all independent TonAPI + DB queries concurrently for fast end-to-end latency.
	wg.Add(8)
	go func() {
		defer wg.Done()
		accountDetail, accountErr = s.tonClient.GetAccountFullDetail(scanCtx, rawAddr)
	}()
	go func() {
		defer wg.Done()
		if aud, err := s.tonClient.AuditWalletSecurity(scanCtx, rawAddr); err == nil {
			securityAudit = aud
		}
	}()
	go func() {
		defer wg.Done()
		if doms, err := s.tonClient.GetAccountDNSBackresolve(scanCtx, rawAddr); err == nil {
			backresolve = doms
		}
	}()
	go func() {
		defer wg.Done()
		if items, trunc, err := s.tonClient.GetAllOwnerNFTs(scanCtx, rawAddr, 500); err == nil {
			allNFTs = items
			nftsTruncated = trunc
		}
	}()
	go func() {
		defer wg.Done()
		if j, err := s.tonClient.GetOwnerJettons(scanCtx, rawAddr); err == nil {
			jettons = j
		}
	}()
	go func() {
		defer wg.Done()
		if pools, err := s.tonClient.GetOwnerStakingPools(scanCtx, rawAddr); err == nil {
			stakingPools = pools
		}
	}()
	go func() {
		defer wg.Done()
		if evs, more, err := s.tonClient.GetAccountEventsPaginated(scanCtx, rawAddr, 3); err == nil {
			events = evs
			hasMoreEvents = more
		}
	}()
	go func() {
		defer wg.Done()
		tonUsdRate = s.getTonUsdRate(scanCtx)
		giftFloorMap = s.loadGiftCollectionFloors(scanCtx)
	}()
	wg.Wait()

	if accountErr != nil && accountDetail == nil {
		return nil, fmt.Errorf("failed to fetch TON account: %w", accountErr)
	}
	if accountDetail == nil {
		accountDetail = &tonapi.AccountFullDetail{
			Address:    rawAddr,
			Status:     "nonexist",
			Interfaces: []string{},
		}
	}
	if accountDetail.Address != "" {
		rawAddr = tonapi.NormalizeToRawAddress(accountDetail.Address)
	}
	if tonUsdRate <= 0 {
		tonUsdRate = 2.50
	}

	friendlyAddr := tonapi.RawToFriendly(rawAddr, false)
	bounceableAddr := tonapi.RawToFriendly(rawAddr, true)

	// Build primary reverse-DNS lookup set
	primaryDNSSet := make(map[string]bool)
	if accountDetail.Name != "" {
		primaryDNSSet[strings.ToLower(strings.TrimSpace(accountDetail.Name))] = true
	}
	for _, d := range backresolve {
		primaryDNSSet[strings.ToLower(strings.TrimSpace(d))] = true
	}

	// 2. Classify all owned NFTs into Usernames, +888 Numbers, On-Chain Telegram Gifts, .ton DNS, Other NFTs
	var (
		rawUsernames     []tonapi.RichNFTItem
		rawNumbers       []tonapi.RichNFTItem
		rawGifts         []tonapi.RichNFTItem
		tonDomains       []WalletTonDomainAsset
		otherNFTs        []WalletOtherNFTAsset
		spamNFTsFiltered int
		listedForSaleCnt int
	)

	for _, item := range allNFTs {
		if strings.EqualFold(item.Trust, "blacklist") {
			spamNFTsFiltered++
			continue
		}
		if item.Sale != nil && item.Sale.Price.Value != "" {
			listedForSaleCnt++
		}

		colRaw := tonapi.NormalizeToRawAddress(item.Collection.Address)
		dnsLower := strings.ToLower(strings.TrimSpace(item.DNS))

		switch {
		case colRaw == tonapi.RawUsernamesCollectionAddr || strings.HasSuffix(dnsLower, ".t.me"):
			rawUsernames = append(rawUsernames, item)
		case colRaw == tonapi.RawAnonymousNumbersCollectionAddr:
			rawNumbers = append(rawNumbers, item)
		case isTelegramCollectibleGiftNFT(item):
			rawGifts = append(rawGifts, item)
		case colRaw == tonapi.RawTonDNSCollectionAddr || strings.HasSuffix(dnsLower, ".ton"):
			dom := dnsLower
			if dom == "" {
				dom = strings.ToLower(strings.TrimSpace(item.Metadata.Name))
			}
			saleTON, onSale, _ := parseNFTSale(item.Sale)
			tonDomains = append(tonDomains, WalletTonDomainAsset{
				Domain:       dom,
				NFTAddress:   tonapi.RawToFriendly(item.Address, true),
				OnSale:       onSale,
				SalePriceTON: saleTON,
				IsPrimaryDNS: primaryDNSSet[dom],
			})
		default:
			saleTON, onSale, _ := parseNFTSale(item.Sale)
			colName := strings.TrimSpace(item.Collection.Name)
			if colName == "" {
				colName = "Standalone NFT"
			}
			name := strings.TrimSpace(item.Metadata.Name)
			if name == "" {
				name = fmt.Sprintf("%s #%d", colName, item.IndexInt())
			}
			otherNFTs = append(otherNFTs, WalletOtherNFTAsset{
				Name:           name,
				CollectionName: colName,
				NFTAddress:     tonapi.RawToFriendly(item.Address, true),
				ImageURL:       item.BestPreviewURL(),
				Verified:       item.Verified,
				OnSale:         onSale,
				SalePriceTON:   saleTON,
			})
		}
	}

	// 3. Process & price Usernames + batch DB last-sale lookup + concurrent t.me registration probe
	usernames, usernamesTON := s.processUsernames(scanCtx, rawUsernames, primaryDNSSet, tonUsdRate)

	// 4. Process & price +888 Anonymous Numbers with NV-Engine
	numbers, numbersTON := s.processNumbers(scanCtx, rawNumbers, tonUsdRate)

	// 5. Process & price On-Chain Telegram Collectible Gifts
	gifts, giftsTON := s.processGifts(rawGifts, giftFloorMap, tonUsdRate)

	// 6. Group Other NFTs by collection
	otherGroups := groupOtherNFTs(otherNFTs)

	// 7. Process Verified Jettons + Staking Pools
	tokens, jettonsUSD, spamTokensHidden := processJettons(jettons)
	stakingHoldings, stakedTON := processStakingPools(stakingPools, tonUsdRate)

	// 8. Decode ALL On-Chain Events (Stars, Premium, Ads, Creator Revenue, Auctions, Cashflow, Timeline)
	economy, activity, timeline := DecodeWalletEvents(events, rawAddr, tonUsdRate, hasMoreEvents)

	// 9. Build Registered Telegram Identity Summary
	tgIdentity := buildTelegramIdentity(accountDetail, backresolve, usernames, numbers)

	// 10. Compute Net Worth Summary
	liquidTON := round2(float64(accountDetail.Balance) / 1e9)
	liquidTONUSD := round2(liquidTON * tonUsdRate)
	stakedTON = round2(stakedTON)
	stakedTONUSD := round2(stakedTON * tonUsdRate)
	jettonsUSD = round2(jettonsUSD)
	jettonsTON := round2(jettonsUSD / tonUsdRate)

	usernamesTON = round2(usernamesTON)
	numbersTON = round2(numbersTON)
	giftsTON = round2(giftsTON)
	collectiblesTON := round2(usernamesTON + numbersTON + giftsTON)
	collectiblesUSD := round2(collectiblesTON * tonUsdRate)

	totalNetWorthTON := round2(liquidTON + stakedTON + jettonsTON + collectiblesTON)
	totalNetWorthUSD := round2(totalNetWorthTON * tonUsdRate)

	summary := WalletNetWorthSummary{
		TotalNetWorthTON: totalNetWorthTON,
		TotalNetWorthUSD: totalNetWorthUSD,
		LiquidTON:        liquidTON,
		LiquidTONUSD:     liquidTONUSD,
		StakedTON:        stakedTON,
		StakedTONUSD:     stakedTONUSD,
		JettonsUSD:       jettonsUSD,
		JettonsTON:       jettonsTON,
		UsernamesCount:   len(usernames),
		UsernamesTON:     usernamesTON,
		UsernamesUSD:     round2(usernamesTON * tonUsdRate),
		NumbersCount:     len(numbers),
		NumbersTON:       numbersTON,
		NumbersUSD:       round2(numbersTON * tonUsdRate),
		GiftsCount:       len(gifts),
		GiftsTON:         giftsTON,
		GiftsUSD:         round2(giftsTON * tonUsdRate),
		TonDomainsCount:  len(tonDomains),
		OtherNFTsCount:   len(otherNFTs),
		TotalNFTsCount:   len(usernames) + len(numbers) + len(gifts) + len(tonDomains) + len(otherNFTs),
		CollectiblesTON:  collectiblesTON,
		CollectiblesUSD:  collectiblesUSD,
		ListedForSaleCnt: listedForSaleCnt,
	}

	// 11. Compute Collector Tier & Badges
	walletVersion := "unknown"
	if securityAudit != nil && securityAudit.WalletVersion != "" {
		walletVersion = securityAudit.WalletVersion
	} else if len(accountDetail.Interfaces) > 0 {
		walletVersion = accountDetail.Interfaces[0]
	}

	collectorTier, badges := computeCollectorProfile(summary, economy, tgIdentity, usernames, numbers, gifts, tonDomains, activity, securityAudit)

	lastActStr := ""
	if accountDetail.LastActivity > 0 {
		lastActStr = time.Unix(accountDetail.LastActivity, 0).UTC().Format(time.RFC3339)
	}

	if tonDomains == nil {
		tonDomains = []WalletTonDomainAsset{}
	}
	if otherNFTs == nil {
		otherNFTs = []WalletOtherNFTAsset{}
	}

	res := &WalletIntelResponse{
		Address:          friendlyAddr,
		BounceableAddr:   bounceableAddr,
		RawAddress:       rawAddr,
		ResolvedFrom:     resolvedFrom,
		ResolvedType:     resolvedType,
		Status:           accountDetail.Status,
		WalletVersion:    walletVersion,
		Interfaces:       accountDetail.Interfaces,
		IsWallet:         accountDetail.IsWallet,
		IsScam:           accountDetail.IsScam,
		LastActivityAt:   lastActStr,
		TonUsdRate:       round2(tonUsdRate),
		ScannedAt:        time.Now().UTC().Format(time.RFC3339),
		CacheHit:         false,
		Summary:          summary,
		TelegramIdentity: tgIdentity,
		Security:         securityAudit,
		TelegramEconomy:  economy,
		Usernames:        usernames,
		Numbers:          numbers,
		Gifts:            gifts,
		TonDomains:       tonDomains,
		OtherNFTs:        otherNFTs,
		OtherNFTGroups:   otherGroups,
		Tokens:           tokens,
		StakingPools:     stakingHoldings,
		Activity:         activity,
		Timeline:         timeline,
		CollectorTier:    collectorTier,
		Badges:           badges,
		SpamNFTsFiltered: spamNFTsFiltered,
		SpamTokensHidden: spamTokensHidden,
		NFTsTruncated:    nftsTruncated,
	}

	// Cache for 3 minutes in Dragonfly
	if s.cache != nil && s.cache.Client != nil {
		if payload, mErr := json.Marshal(res); mErr == nil {
			s.cache.Client.Set(context.Background(), cacheKey, payload, 3*time.Minute)
		}
	}

	return res, nil
}

// ── Asset Classifiers & Valuators ──────────────────────────────────────────

func parseNFTSale(sale *tonapi.NFTSale) (priceTON float64, onSale bool, market string) {
	if sale == nil || sale.Price.Value == "" {
		return 0, false, ""
	}
	val, err := strconv.ParseFloat(sale.Price.Value, 64)
	if err != nil || val <= 0 {
		return 0, false, ""
	}
	token := strings.ToLower(strings.TrimSpace(sale.Price.TokenName))
	if token == "" || token == "ton" || token == "nanoton" {
		val = val / 1e9
	}
	return round2(val), true, strings.TrimSpace(sale.Market.Name)
}

// isTelegramCollectibleGiftNFT accurately distinguishes on-chain Telegram Collectible Gifts
// (including partner collections like Snoop Dogg, Khabib, etc.) from ordinary TON NFTs.
func isTelegramCollectibleGiftNFT(item tonapi.RichNFTItem) bool {
	colDesc := strings.ToLower(item.Collection.Description)
	if strings.Contains(colDesc, "gifts section of their telegram account") ||
		strings.Contains(colDesc, "telegram gift") {
		return true
	}

	metaDesc := strings.ToLower(item.Metadata.Description)
	if strings.Contains(metaDesc, "gifts section of their telegram") {
		return true
	}

	// Check canonical / dynamic 120+ Telegram Gift catalog (strip plural trailing 's')
	colName := strings.TrimSpace(item.Collection.Name)
	if colName != "" && item.Verified {
		cat := traits.GetGlobalCatalog()
		for _, candidate := range giftCollectionNameCandidates(colName) {
			if _, ok := cat.ResolveCollection(candidate); ok {
				return true
			}
			slug := traits.NormalizeSlug(candidate)
			if _, ok := traits.CanonicalCollections[slug]; ok {
				return true
			}
		}
	}

	// Attribute fingerprint check: official Telegram gifts ALWAYS have Model + Backdrop + Symbol
	if item.Verified && len(item.Metadata.Attributes) >= 3 {
		var hasModel, hasBackdrop, hasSymbol bool
		for _, a := range item.Metadata.Attributes {
			switch strings.ToLower(strings.TrimSpace(a.TraitType)) {
			case "model":
				hasModel = true
			case "backdrop":
				hasBackdrop = true
			case "symbol":
				hasSymbol = true
			}
		}
		if hasModel && hasBackdrop && hasSymbol {
			return true
		}
	}

	return false
}

func giftCollectionNameCandidates(raw string) []string {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return nil
	}
	out := []string{clean}
	lower := strings.ToLower(clean)
	if strings.HasSuffix(lower, "ies") && len(clean) > 4 {
		out = append(out, clean[:len(clean)-3]+"y")
	} else if strings.HasSuffix(lower, "es") && len(clean) > 3 {
		out = append(out, clean[:len(clean)-2])
		out = append(out, clean[:len(clean)-1])
	} else if strings.HasSuffix(lower, "s") && len(clean) > 2 {
		out = append(out, clean[:len(clean)-1])
	}
	return out
}

func (s *WalletIntelService) loadGiftCollectionFloors(ctx context.Context) map[string]float64 {
	floors := make(map[string]float64)
	if s.giftsRepo == nil {
		return floors
	}
	snaps, err := s.giftsRepo.GetVenueSnapshots(ctx, "")
	if err != nil {
		return floors
	}
	for _, sn := range snaps {
		f, _ := sn.FloorPriceGRAM.Float64()
		if f <= 0 {
			continue
		}
		key := traits.NormalizeSlug(sn.ModelID)
		if existing, ok := floors[key]; !ok || f < existing {
			floors[key] = f
		}
	}
	return floors
}

func (s *WalletIntelService) processUsernames(
	ctx context.Context,
	items []tonapi.RichNFTItem,
	primaryDNSSet map[string]bool,
	tonUsdRate float64,
) ([]WalletUsernameAsset, float64) {
	if len(items) == 0 {
		return []WalletUsernameAsset{}, 0
	}

	// Extract handles and batch-query latest DB sales in a single SQL query
	handles := make([]string, 0, len(items))
	handleSeen := make(map[string]bool)
	for _, it := range items {
		h := extractUsernameFromNFT(it)
		if h != "" && !handleSeen[h] {
			handleSeen[h] = true
			handles = append(handles, h)
		}
	}

	lastSaleMap := make(map[string]float64)
	if s.db != nil && s.db.Pool != nil && len(handles) > 0 {
		rows, err := s.db.Pool.Query(ctx, `
			SELECT DISTINCT ON (LOWER(username)) LOWER(username), sale_price_ton::float8
			FROM username_sales
			WHERE LOWER(username) = ANY($1)
			ORDER BY LOWER(username), sale_date DESC`, handles)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var u string
				var price float64
				if rows.Scan(&u, &price) == nil && price > 0 {
					lastSaleMap[u] = price
				}
			}
		}
	}

	assets := make([]WalletUsernameAsset, 0, len(items))
	seen := make(map[string]bool)
	var totalTON float64

	for _, it := range items {
		h := extractUsernameFromNFT(it)
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true

		saleTON, onSale, market := parseNFTSale(it.Sale)
		estTON := estimateUsernameQuickTON(h, lastSaleMap[h], saleTON)
		totalTON += estTON

		isPrimary := primaryDNSSet[h+".t.me"] || primaryDNSSet[h]
		assets = append(assets, WalletUsernameAsset{
			Username:     h,
			NFTAddress:   tonapi.RawToFriendly(it.Address, true),
			Length:       len(h),
			EstimatedTON: round2(estTON),
			EstimatedUSD: round2(estTON * tonUsdRate),
			LastSaleTON:  round2(lastSaleMap[h]),
			OnSale:       onSale,
			SalePriceTON: saleTON,
			MarketName:   market,
			IsPrimaryDNS: isPrimary,
			TelegramType: "unknown",
			FragmentURL:  "https://fragment.com/username/" + h,
			TelegramURL:  "https://t.me/" + h,
		})
	}

	// Sort by Primary DNS first, then EstimatedTON descending
	sort.Slice(assets, func(i, j int) bool {
		if assets[i].IsPrimaryDNS != assets[j].IsPrimaryDNS {
			return assets[i].IsPrimaryDNS
		}
		return assets[i].EstimatedTON > assets[j].EstimatedTON
	})

	// Concurrently probe live Telegram registration status (up to 24 highest-priority handles)
	probeTargets := make([]string, 0, minInt(len(assets), 24))
	for i := 0; i < len(assets) && i < 24; i++ {
		probeTargets = append(probeTargets, assets[i].Username)
	}
	probeResults := ProbeTelegramHandlesBatch(ctx, probeTargets, 24)
	for i := range assets {
		if st, ok := probeResults[assets[i].Username]; ok {
			assets[i].Probed = st.Probed
			assets[i].IsRegistered = st.IsRegistered
			assets[i].TelegramType = st.EntityType
			assets[i].TelegramTitle = st.DisplayTitle
			assets[i].TelegramMembers = st.MembersCount
			assets[i].TelegramVerified = st.IsVerified
			assets[i].TelegramAvatar = st.AvatarURL
			assets[i].TelegramBio = st.Bio
		}
	}

	return assets, totalTON
}

func extractUsernameFromNFT(it tonapi.RichNFTItem) string {
	raw := strings.TrimSpace(it.DNS)
	if raw == "" {
		raw = strings.TrimSpace(it.Metadata.Name)
	}
	raw = strings.ToLower(strings.TrimPrefix(raw, "@"))
	raw = strings.TrimSuffix(raw, ".t.me")
	return strings.TrimSpace(raw)
}

// estimateUsernameQuickTON provides a fast, empirical AVM-aligned valuation for bulk wallet holdings
// using our 25,580-sale Fragment cohort quantiles + brand/dictionary/name signals + exact DB sale anchor.
func estimateUsernameQuickTON(username string, lastSaleTON, listingTON float64) float64 {
	lower := strings.ToLower(strings.TrimSpace(username))
	if lower == "" {
		return 10
	}
	hasUnderscore := strings.Contains(lower, "_")
	hasDigits := false
	for i := 0; i < len(lower); i++ {
		if lower[i] >= '0' && lower[i] <= '9' {
			hasDigits = true
			break
		}
	}

	var est float64
	brandTier := avm.CheckGlobalBrand(lower)
	wordRank := avm.RankWord(lower)
	isDict := wordRank > 0 && wordRank <= 20000
	viterbi := avm.ViterbiSegmentUsername(lower)
	profile := avm.AnalyzeCompoundAndNameProfile(lower, viterbi)

	switch {
	case len(lower) == 4 && !hasDigits && !hasUnderscore:
		q := avm.Classify4CharAlphaPattern(lower, isDict, 0.72)
		est = q.P50TON
		if brandTier >= 3 {
			est = math.Max(est, 12000)
		} else if profile.IsPersonalFirstName {
			est = math.Max(est, 3200)
		}
	case len(lower) == 4:
		est = 380
		if hasUnderscore {
			est = 210
		}
	case brandTier >= 3:
		est = 8500
	case brandTier == 2:
		est = 2400
	case isDict && !hasDigits && !hasUnderscore && profile.IsSingleWordHeadword:
		switch {
		case wordRank <= 500:
			est = 4500
		case wordRank <= 2000:
			est = 1600
		case wordRank <= 8000:
			est = 550
		default:
			est = 220
		}
		if len(lower) <= 5 {
			est *= 1.45
		}
	case profile.IsPersonalFirstName && !hasDigits && !hasUnderscore:
		est = 650
		if len(lower) <= 5 {
			est = 1200
		}
	case profile.IsMultiWordCompound && !hasDigits && !hasUnderscore:
		est = 160
		if profile.HasNegativeModifier || profile.HasPossessivePrefix {
			est = 85
		}
	default:
		switch {
		case len(lower) == 5 && !hasDigits && !hasUnderscore:
			est = 190
		case len(lower) == 6 && !hasDigits && !hasUnderscore:
			est = 85
		case len(lower) <= 8:
			est = 38
		default:
			est = 18
		}
		if hasDigits {
			est *= 0.65
		}
		if hasUnderscore {
			est *= 0.55
		}
	}

	// Anchor smoothly to real recorded Fragment sale when available
	if lastSaleTON > 0 {
		est = 0.60*lastSaleTON + 0.40*est
	}
	// Never estimate above a genuine lower live listing ask
	if listingTON > 0 && listingTON < est {
		est = listingTON
	}
	if est < 10 {
		est = 10
	}
	return roundPriceClean(est)
}

func (s *WalletIntelService) processNumbers(
	ctx context.Context,
	items []tonapi.RichNFTItem,
	tonUsdRate float64,
) ([]WalletNumberAsset, float64) {
	if len(items) == 0 {
		return []WalletNumberAsset{}, 0
	}

	assets := make([]WalletNumberAsset, 0, len(items))
	seen := make(map[string]bool)
	var totalTON float64

	for _, it := range items {
		rawNum := strings.TrimSpace(it.Metadata.Name)
		if rawNum == "" {
			rawNum = strings.TrimSpace(it.DNS)
		}
		if rawNum == "" {
			idx := it.IndexInt()
			if idx >= 8000 && idx <= 8999 {
				rawNum = fmt.Sprintf("+888%04d", idx)
			} else if idx > 0 {
				rawNum = fmt.Sprintf("+888%08d", idx)
			}
		}

		norm, err := features.NormalizeNumber(rawNum)
		if err != nil || norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true

		saleTON, onSale, market := parseNFTSale(it.Sale)
		colorName := "Blue"
		for _, a := range it.Metadata.Attributes {
			if strings.EqualFold(a.TraitType, "Color") || strings.EqualFold(a.TraitType, "Theme") {
				if v := strings.TrimSpace(a.Value); v != "" {
					colorName = v
				}
				break
			}
		}

		var (
			estTON      float64
			rarityScore int
			globalRank  int
			club        string
			tier        string
		)

		fv, fvErr := features.ExtractFeatures(norm)
		isGenesis := fvErr == nil && len(fv.Suffix) == 4

		if s.nvEngine != nil {
			if val, vErr := s.nvEngine.Valuate(ctx, norm); vErr == nil && val != nil {
				estTON = val.ExpectedTON.InexactFloat64()
				rarityScore = val.Features.RarityScore
				globalRank = val.GlobalRank
				club = val.CategoryClub
				if val.Color.Name != "" {
					colorName = val.Color.Name
				}
			}
		}
		if estTON <= 0 {
			if isGenesis {
				estTON = 140000
			} else {
				estTON = 3400
			}
		}
		if fvErr == nil {
			if rarityScore == 0 {
				rarityScore = fv.RarityScore
			}
			if globalRank == 0 && s.nvEngine != nil {
				globalRank = s.nvEngine.ComputeRank(fv)
			}
			if club == "" && s.nvEngine != nil {
				club = s.nvEngine.DetermineClub(fv)
			}
			tier = classifyNumberTier(fv)
		} else {
			tier = "STANDARD"
			club = "Standard Collection"
		}

		estTON = roundPriceClean(estTON)
		totalTON += estTON

		digitsOnly := strings.TrimPrefix(norm, "+")
		assets = append(assets, WalletNumberAsset{
			Number:        norm,
			DisplayNumber: features.FormatDisplayNumber(norm),
			NFTAddress:    tonapi.RawToFriendly(it.Address, true),
			IsGenesis:     isGenesis,
			Tier:          tier,
			Club:          club,
			Color:         colorName,
			RarityScore:   rarityScore,
			GlobalRank:    globalRank,
			EstimatedTON:  estTON,
			EstimatedUSD:  round2(estTON * tonUsdRate),
			OnSale:        onSale,
			SalePriceTON:  saleTON,
			MarketName:    market,
			TelegramURL:   "https://t.me/+" + digitsOnly,
			FragmentURL:   "https://fragment.com/number/" + digitsOnly,
		})
	}

	sort.Slice(assets, func(i, j int) bool {
		return assets[i].EstimatedTON > assets[j].EstimatedTON
	})

	return assets, totalTON
}

func classifyNumberTier(fv features.FeatureVector) string {
	if len(fv.Suffix) == 4 {
		return "GENESIS"
	}
	if fv.MaxRun >= 4 || fv.DistinctDigits <= 2 {
		return "GRAIL"
	}
	if fv.IsPalindrome || fv.MirrorScore >= 0.85 || fv.HasMonotonicAsc || fv.HasMonotonicDesc {
		return "APEX"
	}
	if fv.RarityScore >= 72 {
		return "PRIME"
	}
	return "STANDARD"
}

func (s *WalletIntelService) processGifts(
	items []tonapi.RichNFTItem,
	floorMap map[string]float64,
	tonUsdRate float64,
) ([]WalletGiftAsset, float64) {
	if len(items) == 0 {
		return []WalletGiftAsset{}, 0
	}

	cat := traits.GetGlobalCatalog()
	assets := make([]WalletGiftAsset, 0, len(items))
	var totalTON float64

	for _, it := range items {
		rawName := strings.TrimSpace(it.Metadata.Name)
		colName := strings.TrimSpace(it.Collection.Name)

		// Resolve canonical collection & singular name
		modelID := ""
		singularName := colName
		for _, cand := range giftCollectionNameCandidates(colName) {
			if col, ok := cat.ResolveCollection(cand); ok {
				modelID = col.ModelID
				singularName = col.Name
				break
			}
			slug := traits.NormalizeSlug(cand)
			if col, ok := traits.CanonicalCollections[slug]; ok {
				modelID = col.ModelID
				singularName = col.Name
				break
			}
		}
		if modelID == "" {
			// Try prefix from metadata name ("Plush Pepe #559" -> "Plush Pepe")
			baseName := strings.TrimSpace(reGiftSerial.ReplaceAllString(rawName, ""))
			if baseName != "" {
				singularName = baseName
				modelID = traits.NormalizeSlug(baseName)
			} else {
				modelID = traits.NormalizeSlug(colName)
			}
		}

		// Parse serial number
		serialNum := int(it.IndexInt())
		if m := reGiftSerial.FindStringSubmatch(rawName); len(m) >= 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				serialNum = n
			}
		}

		// Extract Model, Backdrop, Symbol attributes
		var modelTrait, backdropTrait, symbolTrait string
		for _, a := range it.Metadata.Attributes {
			switch strings.ToLower(strings.TrimSpace(a.TraitType)) {
			case "model":
				modelTrait = strings.TrimSpace(a.Value)
			case "backdrop":
				backdropTrait = strings.TrimSpace(a.Value)
			case "symbol":
				symbolTrait = strings.TrimSpace(a.Value)
			}
		}

		// Construct canonical Telegram NFT slug: e.g. "PlushPepe-559"
		compactCol := reNonAlnum.ReplaceAllString(singularName, "")
		if compactCol == "" {
			compactCol = reNonAlnum.ReplaceAllString(colName, "")
		}
		slug := compactCol
		if serialNum > 0 {
			slug = fmt.Sprintf("%s-%d", compactCol, serialNum)
		}

		// Black backdrop detection (Onyx Black, Black, Midnight, Obsidian, etc.)
		bdLower := strings.ToLower(backdropTrait)
		isBlackBD := strings.Contains(bdLower, "black") || strings.Contains(bdLower, "onyx") || strings.Contains(bdLower, "obsidian")
		isEliteSerial := traits.IsEliteSerial(serialNum)

		floorTON := floorMap[traits.NormalizeSlug(modelID)]
		if floorTON <= 0 {
			// Try without underscores
			floorTON = floorMap[strings.ReplaceAll(traits.NormalizeSlug(modelID), "_", "")]
		}
		if floorTON <= 0 {
			floorTON = 15.0 // Safe conservative floor fallback for brand-new unindexed gift collections
		}

		saleTON, onSale, market := parseNFTSale(it.Sale)
		estTON := floorTON
		if isBlackBD {
			estTON *= 1.45
		}
		if serialNum == 1 {
			estTON *= 4.0
		} else if serialNum > 0 && serialNum <= 10 {
			estTON *= 2.2
		} else if isEliteSerial {
			estTON *= 1.35
		}
		if onSale && saleTON > 0 && saleTON < estTON*1.8 {
			estTON = 0.5*estTON + 0.5*saleTON
		}
		estTON = round2(estTON)
		totalTON += estTON

		displayName := rawName
		if displayName == "" {
			displayName = fmt.Sprintf("%s #%d", singularName, serialNum)
		}

		assets = append(assets, WalletGiftAsset{
			Slug:            slug,
			Name:            displayName,
			CollectionName:  singularName,
			ModelID:         modelID,
			SerialNumber:    serialNum,
			NFTAddress:      tonapi.RawToFriendly(it.Address, true),
			ModelTrait:      modelTrait,
			BackdropTrait:   backdropTrait,
			SymbolTrait:     symbolTrait,
			ImageURL:        it.BestPreviewURL(),
			IsBlackBackdrop: isBlackBD,
			IsEliteSerial:   isEliteSerial,
			EstimatedTON:    estTON,
			EstimatedUSD:    round2(estTON * tonUsdRate),
			FloorTON:        round2(floorTON),
			OnSale:          onSale,
			SalePriceTON:    saleTON,
			MarketName:      market,
			TelegramNFTURL:  "https://t.me/nft/" + slug,
		})
	}

	sort.Slice(assets, func(i, j int) bool {
		return assets[i].EstimatedTON > assets[j].EstimatedTON
	})

	return assets, totalTON
}

func groupOtherNFTs(items []WalletOtherNFTAsset) []WalletNFTCollectionGroup {
	if len(items) == 0 {
		return []WalletNFTCollectionGroup{}
	}
	byCol := make(map[string]*WalletNFTCollectionGroup)
	for _, it := range items {
		g, ok := byCol[it.CollectionName]
		if !ok {
			g = &WalletNFTCollectionGroup{
				CollectionName: it.CollectionName,
				SampleImage:    it.ImageURL,
				Verified:       it.Verified,
			}
			byCol[it.CollectionName] = g
		}
		g.Count++
		if g.SampleImage == "" && it.ImageURL != "" {
			g.SampleImage = it.ImageURL
		}
		if it.Verified {
			g.Verified = true
		}
	}
	out := make([]WalletNFTCollectionGroup, 0, len(byCol))
	for _, g := range byCol {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Verified != out[j].Verified {
			return out[i].Verified
		}
		return out[i].Count > out[j].Count
	})
	return out
}

func processJettons(items []tonapi.JettonBalanceItem) ([]WalletTokenHolding, float64, int) {
	if len(items) == 0 {
		return []WalletTokenHolding{}, 0, 0
	}
	var (
		tokens       []WalletTokenHolding
		totalUSD     float64
		hiddenSpam   int
	)

	for _, jb := range items {
		verif := strings.ToLower(strings.TrimSpace(jb.Jetton.Verification))
		if verif == "blacklist" {
			hiddenSpam++
			continue
		}

		balFloat := parseBigDecimal(jb.Balance, jb.Jetton.Decimals)
		if balFloat <= 0 {
			continue
		}

		usdPrice := jb.Price.Prices["USD"]
		if usdPrice <= 0 {
			usdPrice = jb.Price.Prices["usd"]
		}
		valUSD := balFloat * usdPrice

		// Filter unverified spam airdrop tokens with zero or dust value
		if verif != "whitelist" && valUSD < 0.25 {
			hiddenSpam++
			continue
		}

		diff := jb.Price.Diff24h["USD"]
		if diff == "" {
			diff = jb.Price.Diff24h["usd"]
		}

		totalUSD += valUSD
		tokens = append(tokens, WalletTokenHolding{
			Symbol:       strings.TrimSpace(jb.Jetton.Symbol),
			Name:         strings.TrimSpace(jb.Jetton.Name),
			Address:      tonapi.RawToFriendly(jb.Jetton.Address, true),
			Balance:      round4(balFloat),
			PriceUSD:     round4(usdPrice),
			ValueUSD:     round2(valUSD),
			Diff24h:      diff,
			ImageURL:     jb.Jetton.Image,
			Verification: verif,
		})
	}

	sort.Slice(tokens, func(i, j int) bool {
		return tokens[i].ValueUSD > tokens[j].ValueUSD
	})

	if tokens == nil {
		tokens = []WalletTokenHolding{}
	}
	return tokens, totalUSD, hiddenSpam
}

func parseBigDecimal(raw string, decimals int) float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "0" {
		return 0
	}
	bi, ok := new(big.Int).SetString(raw, 10)
	if !ok {
		return 0
	}
	bf := new(big.Float).SetInt(bi)
	if decimals > 0 && decimals <= 36 {
		denom := new(big.Float).SetFloat64(math.Pow10(decimals))
		bf.Quo(bf, denom)
	}
	f, _ := bf.Float64()
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

func processStakingPools(pools []tonapi.StakingPoolInfo, tonUsdRate float64) ([]WalletStakingHolding, float64) {
	if len(pools) == 0 {
		return []WalletStakingHolding{}, 0
	}
	out := make([]WalletStakingHolding, 0, len(pools))
	var totalStaked float64
	for _, p := range pools {
		amt := float64(p.Amount) / 1e9
		pDep := float64(p.PendingDeposit) / 1e9
		pWith := float64(p.PendingWithdraw) / 1e9
		rWith := float64(p.ReadyWithdraw) / 1e9
		sum := amt + pDep + pWith + rWith
		if sum <= 0.001 {
			continue
		}
		totalStaked += sum
		out = append(out, WalletStakingHolding{
			PoolAddress:        tonapi.RawToFriendly(p.Pool, true),
			AmountTON:          round2(amt),
			PendingDepositTON:  round2(pDep),
			PendingWithdrawTON: round2(pWith),
			ReadyWithdrawTON:   round2(rWith),
			TotalTON:           round2(sum),
			TotalUSD:           round2(sum * tonUsdRate),
		})
	}
	return out, totalStaked
}

// ── On-Chain Telegram & Fragment Economy Decoder ───────────────────────────

// DecodeWalletEvents parses TonAPI account events into structured Telegram Stars, Premium,
// Ads, Creator Revenue, Fragment Auctions, Cashflow, and human-readable Timeline feeds.
func DecodeWalletEvents(
	events []tonapi.WalletAccountEvent,
	walletRawAddr string,
	tonUsdRate float64,
	hasMore bool,
) (WalletTelegramEconomy, WalletActivityStats, []WalletTimelineEntry) {
	walletRaw := tonapi.NormalizeToRawAddress(walletRawAddr)

	econ := WalletTelegramEconomy{
		Stars: StarsEconomySummary{
			History: []StarsPurchaseItem{},
		},
		Premium: PremiumEconomySummary{
			History: []PremiumPurchaseItem{},
		},
		Ads: AdsEconomySummary{
			History: []AdsTopupItem{},
		},
		CreatorRevenue: CreatorRevenueSummary{
			History: []CreatorPayoutItem{},
		},
		FragmentTrading: FragmentTradingSummary{
			SoldAssets: []FragmentSoldAssetItem{},
		},
	}

	act := WalletActivityStats{
		EventsScanned: len(events),
		HasMoreEvents: hasMore,
	}

	timeline := make([]WalletTimelineEntry, 0, 40)
	activeDaySet := make(map[string]struct{})
	var oldestTS, newestTS int64

	for _, ev := range events {
		if ev.IsScam {
			act.ScamEventsFiltered++
			continue
		}
		if ev.Timestamp > 0 {
			if oldestTS == 0 || ev.Timestamp < oldestTS {
				oldestTS = ev.Timestamp
			}
			if ev.Timestamp > newestTS {
				newestTS = ev.Timestamp
			}
			activeDaySet[time.Unix(ev.Timestamp, 0).UTC().Format("2006-01-02")] = struct{}{}
		}
		tsStr := ""
		if ev.Timestamp > 0 {
			tsStr = time.Unix(ev.Timestamp, 0).UTC().Format(time.RFC3339)
		}

		for _, action := range ev.Actions {
			if action.Status != "" && !strings.EqualFold(action.Status, "ok") {
				continue
			}

			switch {
			case action.TonTransfer != nil:
				tt := action.TonTransfer
				senderRaw := tonapi.NormalizeToRawAddress(tt.Sender.Address)
				recipRaw := tonapi.NormalizeToRawAddress(tt.Recipient.Address)
				tonAmt := float64(tt.Amount) / 1e9
				usdAmt := round2(tonAmt * tonUsdRate)
				isOut := senderRaw == walletRaw
				isIn := recipRaw == walletRaw

				if isOut {
					act.TONOutflow += tonAmt
				}
				if isIn {
					act.TONInflow += tonAmt
				}

				comment := strings.TrimSpace(tt.Comment)
				refCode := extractRefCode(comment)

				// 1. Telegram Stars Purchase
				if isOut && (recipRaw == tonapi.FragmentStarsContractRaw || reStarsComment.MatchString(comment)) {
					starsCnt := 0
					if m := reStarsComment.FindStringSubmatch(comment); len(m) >= 2 {
						starsCnt, _ = strconv.Atoi(strings.ReplaceAll(m[1], ",", ""))
					}
					if starsCnt > 0 || recipRaw == tonapi.FragmentStarsContractRaw {
						econ.Stars.PurchaseCount++
						econ.Stars.TotalStars += starsCnt
						econ.Stars.TotalTON += tonAmt
						if econ.Stars.LastPurchaseAt == "" {
							econ.Stars.LastPurchaseAt = tsStr
						}
						if len(econ.Stars.History) < 25 {
							econ.Stars.History = append(econ.Stars.History, StarsPurchaseItem{
								Stars:     starsCnt,
								AmountTON: round4(tonAmt),
								AmountUSD: usdAmt,
								Timestamp: tsStr,
								RefCode:   refCode,
								EventID:   ev.EventID,
							})
						}
						title := fmt.Sprintf("Bought %d Telegram Stars", starsCnt)
						if starsCnt == 0 {
							title = "Telegram Stars Purchase"
						}
						timeline = appendTimeline(timeline, WalletTimelineEntry{
							EventID:   ev.EventID,
							Category:  "stars",
							Direction: "out",
							Title:     title,
							Subtitle:  refCode,
							AmountTON: round4(tonAmt),
							AmountUSD: usdAmt,
							Timestamp: tsStr,
						})
						continue
					}
				}

				// 2. Telegram Premium Purchase
				if isOut && (rePremiumComment.MatchString(comment) || (recipRaw == tonapi.FragmentPremiumAuctionContractRaw && strings.Contains(strings.ToLower(comment), "premium"))) {
					months := 3
					planLabel := "3m"
					if m := rePremiumComment.FindStringSubmatch(comment); len(m) >= 3 {
						qty, _ := strconv.Atoi(m[1])
						unit := strings.ToLower(m[2])
						if strings.HasPrefix(unit, "year") {
							months = qty * 12
							planLabel = fmt.Sprintf("%dy", qty)
						} else if qty > 0 {
							months = qty
							planLabel = fmt.Sprintf("%dm", qty)
						}
					}
					econ.Premium.PurchaseCount++
					econ.Premium.TotalMonths += months
					econ.Premium.TotalTON += tonAmt
					switch months {
					case 3:
						econ.Premium.Count3Months++
					case 6:
						econ.Premium.Count6Months++
					default:
						if months >= 12 {
							econ.Premium.Count12Months++
						}
					}
					if econ.Premium.LastPurchaseAt == "" {
						econ.Premium.LastPurchaseAt = tsStr
					}
					if len(econ.Premium.History) < 25 {
						econ.Premium.History = append(econ.Premium.History, PremiumPurchaseItem{
							Months:    months,
							PlanLabel: planLabel,
							AmountTON: round4(tonAmt),
							AmountUSD: usdAmt,
							Timestamp: tsStr,
							RefCode:   refCode,
							EventID:   ev.EventID,
						})
					}
					timeline = appendTimeline(timeline, WalletTimelineEntry{
						EventID:   ev.EventID,
						Category:  "premium",
						Direction: "out",
						Title:     fmt.Sprintf("Telegram Premium (%s)", planLabel),
						Subtitle:  refCode,
						AmountTON: round4(tonAmt),
						AmountUSD: usdAmt,
						Timestamp: tsStr,
					})
					continue
				}

				// 3. Telegram Ads Account Top-Up
				if isOut && (recipRaw == tonapi.FragmentAdsContractRaw || reAdsComment.MatchString(comment)) {
					econ.Ads.TopupCount++
					econ.Ads.TotalTON += tonAmt
					if tonAmt > econ.Ads.LargestTopupTON {
						econ.Ads.LargestTopupTON = round2(tonAmt)
					}
					if econ.Ads.LastTopupAt == "" {
						econ.Ads.LastTopupAt = tsStr
					}
					if len(econ.Ads.History) < 25 {
						econ.Ads.History = append(econ.Ads.History, AdsTopupItem{
							AmountTON: round2(tonAmt),
							AmountUSD: usdAmt,
							Timestamp: tsStr,
							RefCode:   refCode,
							EventID:   ev.EventID,
						})
					}
					timeline = appendTimeline(timeline, WalletTimelineEntry{
						EventID:   ev.EventID,
						Category:  "ads",
						Direction: "out",
						Title:     "Telegram Ads Top-Up",
						Subtitle:  refCode,
						AmountTON: round2(tonAmt),
						AmountUSD: usdAmt,
						Timestamp: tsStr,
					})
					continue
				}

				// 4. Telegram Creator & Affiliate Revenue (Channel / Bot / User Rewards)
				if isIn && (senderRaw == tonapi.FragmentChannelBotRewardContractRaw ||
					senderRaw == tonapi.FragmentUserRewardContractRaw ||
					reRewardComment.MatchString(comment)) {
					source := "channel"
					if m := reRewardComment.FindStringSubmatch(comment); len(m) >= 2 {
						source = strings.ToLower(m[1])
					} else if senderRaw == tonapi.FragmentUserRewardContractRaw {
						source = "user"
					}
					econ.CreatorRevenue.TotalCount++
					econ.CreatorRevenue.TotalTON += tonAmt
					switch source {
					case "bot":
						econ.CreatorRevenue.BotCount++
						econ.CreatorRevenue.BotTON += tonAmt
					case "user":
						econ.CreatorRevenue.UserRewardCount++
						econ.CreatorRevenue.UserRewardTON += tonAmt
					default:
						econ.CreatorRevenue.ChannelCount++
						econ.CreatorRevenue.ChannelTON += tonAmt
					}
					if econ.CreatorRevenue.LastPayoutAt == "" {
						econ.CreatorRevenue.LastPayoutAt = tsStr
					}
					if len(econ.CreatorRevenue.History) < 25 {
						econ.CreatorRevenue.History = append(econ.CreatorRevenue.History, CreatorPayoutItem{
							Source:    source,
							AmountTON: round2(tonAmt),
							AmountUSD: usdAmt,
							Timestamp: tsStr,
							RefCode:   refCode,
							EventID:   ev.EventID,
						})
					}
					timeline = appendTimeline(timeline, WalletTimelineEntry{
						EventID:   ev.EventID,
						Category:  "creator_reward",
						Direction: "in",
						Title:     fmt.Sprintf("Telegram %s Revenue", strings.Title(source)),
						Subtitle:  refCode,
						AmountTON: round2(tonAmt),
						AmountUSD: usdAmt,
						Timestamp: tsStr,
					})
					continue
				}

				// 5. Fragment Auction Proceeds (Asset Sold on Fragment!)
				if isIn && (senderRaw == tonapi.FragmentPremiumAuctionContractRaw || reProceedsAsset.MatchString(comment)) {
					assetName := "Fragment Collectible"
					if m := reProceedsAsset.FindStringSubmatch(comment); len(m) >= 2 {
						assetName = strings.TrimRight(m[1], ".,;")
					}
					econ.FragmentTrading.AuctionSalesCount++
					econ.FragmentTrading.AuctionSalesTON += tonAmt
					if len(econ.FragmentTrading.SoldAssets) < 30 {
						econ.FragmentTrading.SoldAssets = append(econ.FragmentTrading.SoldAssets, FragmentSoldAssetItem{
							Asset:     assetName,
							AmountTON: round2(tonAmt),
							AmountUSD: usdAmt,
							Timestamp: tsStr,
							EventID:   ev.EventID,
						})
					}
					timeline = appendTimeline(timeline, WalletTimelineEntry{
						EventID:   ev.EventID,
						Category:  "auction_sale",
						Direction: "in",
						Title:     fmt.Sprintf("Sold %s on Fragment", assetName),
						AmountTON: round2(tonAmt),
						AmountUSD: usdAmt,
						Timestamp: tsStr,
					})
					continue
				}

				// 6. Fragment Gift Minter Activity
				if recipRaw == tonapi.FragmentGiftMinterContractRaw || senderRaw == tonapi.FragmentGiftMinterContractRaw {
					econ.FragmentTrading.GiftMintsCount++
					if isOut {
						econ.FragmentTrading.GiftMintsTON += tonAmt
					}
					timeline = appendTimeline(timeline, WalletTimelineEntry{
						EventID:   ev.EventID,
						Category:  "gift_mint",
						Direction: map[bool]string{true: "out", false: "in"}[isOut],
						Title:     "Telegram Gift On-Chain Mint",
						AmountTON: round4(tonAmt),
						AmountUSD: usdAmt,
						Timestamp: tsStr,
					})
					continue
				}

				// Notable non-dust TON transfers (>= 1 TON) for Timeline
				if tonAmt >= 1.0 && !tt.Sender.IsScam && !tt.Recipient.IsScam {
					peerLabel := tt.Recipient.Name
					dir := "out"
					if isIn {
						peerLabel = tt.Sender.Name
						dir = "in"
					}
					if peerLabel == "" {
						if isIn {
							peerLabel = shortAddr(tonapi.RawToFriendly(senderRaw, false))
						} else {
							peerLabel = shortAddr(tonapi.RawToFriendly(recipRaw, false))
						}
					}
					title := fmt.Sprintf("Sent TON to %s", peerLabel)
					if isIn {
						title = fmt.Sprintf("Received TON from %s", peerLabel)
					}
					timeline = appendTimeline(timeline, WalletTimelineEntry{
						EventID:   ev.EventID,
						Category:  "ton_transfer",
						Direction: dir,
						Title:     title,
						Subtitle:  truncateStr(comment, 72),
						AmountTON: round2(tonAmt),
						AmountUSD: usdAmt,
						Timestamp: tsStr,
					})
				}

			case action.AuctionBid != nil:
				ab := action.AuctionBid
				valTON := parseNanoPriceTON(ab.Amount)
				if tonapi.NormalizeToRawAddress(ab.Bidder.Address) == walletRaw {
					econ.FragmentTrading.AuctionBidsCount++
					econ.FragmentTrading.AuctionBidsTON += valTON
					targetName := ab.Auction.Name
					if ab.NFT != nil {
						if ab.NFT.DNS != "" {
							targetName = ab.NFT.DNS
						} else if ab.NFT.Metadata.Name != "" {
							targetName = ab.NFT.Metadata.Name
						}
					}
					if targetName == "" {
						targetName = "Fragment Auction"
					}
					timeline = appendTimeline(timeline, WalletTimelineEntry{
						EventID:   ev.EventID,
						Category:  "auction_bid",
						Direction: "out",
						Title:     fmt.Sprintf("Bid on %s", targetName),
						AmountTON: round2(valTON),
						AmountUSD: round2(valTON * tonUsdRate),
						Timestamp: tsStr,
					})
				}

			case action.NftPurchase != nil:
				np := action.NftPurchase
				valTON := parseNanoPriceTON(np.Amount)
				nftLabel := np.NFT.Metadata.Name
				if nftLabel == "" {
					nftLabel = np.NFT.DNS
				}
				if nftLabel == "" {
					nftLabel = "NFT Collectible"
				}
				if tonapi.NormalizeToRawAddress(np.Buyer.Address) == walletRaw {
					econ.FragmentTrading.NFTBuysCount++
					econ.FragmentTrading.NFTBuysTON += valTON
					timeline = appendTimeline(timeline, WalletTimelineEntry{
						EventID:   ev.EventID,
						Category:  "nft_purchase",
						Direction: "out",
						Title:     fmt.Sprintf("Bought %s", nftLabel),
						Subtitle:  np.NFT.Collection.Name,
						AmountTON: round2(valTON),
						AmountUSD: round2(valTON * tonUsdRate),
						Timestamp: tsStr,
					})
				} else if tonapi.NormalizeToRawAddress(np.Seller.Address) == walletRaw {
					econ.FragmentTrading.NFTSellsCount++
					econ.FragmentTrading.NFTSellsTON += valTON
					timeline = appendTimeline(timeline, WalletTimelineEntry{
						EventID:   ev.EventID,
						Category:  "auction_sale",
						Direction: "in",
						Title:     fmt.Sprintf("Sold %s", nftLabel),
						Subtitle:  np.NFT.Collection.Name,
						AmountTON: round2(valTON),
						AmountUSD: round2(valTON * tonUsdRate),
						Timestamp: tsStr,
					})
				}

			case action.NftItemTransfer != nil:
				act.NFTTransfersCount++

			case action.JettonSwap != nil:
				act.SwapsCount++
				js := action.JettonSwap
				tonAmt := math.Max(float64(js.TonIn), float64(js.TonOut)) / 1e9
				timeline = appendTimeline(timeline, WalletTimelineEntry{
					EventID:   ev.EventID,
					Category:  "swap",
					Direction: "neutral",
					Title:     fmt.Sprintf("DEX Swap (%s)", strings.ToUpper(js.Dex)),
					Subtitle:  action.SimplePreview.Description,
					AmountTON: round2(tonAmt),
					AmountUSD: round2(tonAmt * tonUsdRate),
					Timestamp: tsStr,
				})

			case action.DepositStake != nil:
				act.StakeOpsCount++
				tonAmt := float64(action.DepositStake.Amount) / 1e9
				timeline = appendTimeline(timeline, WalletTimelineEntry{
					EventID:   ev.EventID,
					Category:  "stake",
					Direction: "out",
					Title:     "Staked TON",
					Subtitle:  action.DepositStake.Pool.Name,
					AmountTON: round2(tonAmt),
					AmountUSD: round2(tonAmt * tonUsdRate),
					Timestamp: tsStr,
				})

			case action.WithdrawStake != nil:
				act.StakeOpsCount++
				tonAmt := float64(action.WithdrawStake.Amount) / 1e9
				timeline = appendTimeline(timeline, WalletTimelineEntry{
					EventID:   ev.EventID,
					Category:  "stake",
					Direction: "in",
					Title:     "Unstaked TON",
					Subtitle:  action.WithdrawStake.Pool.Name,
					AmountTON: round2(tonAmt),
					AmountUSD: round2(tonAmt * tonUsdRate),
					Timestamp: tsStr,
				})
			}
		}
	}

	// Finalize rounded economy totals
	econ.Stars.TotalTON = round2(econ.Stars.TotalTON)
	econ.Stars.TotalUSD = round2(econ.Stars.TotalTON * tonUsdRate)
	if econ.Stars.PurchaseCount > 0 {
		econ.Stars.AvgStarsPerPurchase = econ.Stars.TotalStars / econ.Stars.PurchaseCount
	}

	econ.Premium.TotalTON = round2(econ.Premium.TotalTON)
	econ.Premium.TotalUSD = round2(econ.Premium.TotalTON * tonUsdRate)

	econ.Ads.TotalTON = round2(econ.Ads.TotalTON)
	econ.Ads.TotalUSD = round2(econ.Ads.TotalTON * tonUsdRate)

	econ.CreatorRevenue.TotalTON = round2(econ.CreatorRevenue.TotalTON)
	econ.CreatorRevenue.TotalUSD = round2(econ.CreatorRevenue.TotalTON * tonUsdRate)
	econ.CreatorRevenue.ChannelTON = round2(econ.CreatorRevenue.ChannelTON)
	econ.CreatorRevenue.BotTON = round2(econ.CreatorRevenue.BotTON)
	econ.CreatorRevenue.UserRewardTON = round2(econ.CreatorRevenue.UserRewardTON)

	econ.FragmentTrading.AuctionSalesTON = round2(econ.FragmentTrading.AuctionSalesTON)
	econ.FragmentTrading.AuctionBidsTON = round2(econ.FragmentTrading.AuctionBidsTON)
	econ.FragmentTrading.NFTBuysTON = round2(econ.FragmentTrading.NFTBuysTON)
	econ.FragmentTrading.NFTSellsTON = round2(econ.FragmentTrading.NFTSellsTON)
	econ.FragmentTrading.GiftMintsTON = round2(econ.FragmentTrading.GiftMintsTON)

	econ.TotalSpentTON = round2(econ.Stars.TotalTON + econ.Premium.TotalTON + econ.Ads.TotalTON + econ.FragmentTrading.NFTBuysTON + econ.FragmentTrading.GiftMintsTON)
	econ.TotalSpentUSD = round2(econ.TotalSpentTON * tonUsdRate)
	econ.TotalEarnedTON = round2(econ.CreatorRevenue.TotalTON + econ.FragmentTrading.AuctionSalesTON + econ.FragmentTrading.NFTSellsTON)
	econ.TotalEarnedUSD = round2(econ.TotalEarnedTON * tonUsdRate)

	act.ActiveDays = len(activeDaySet)
	act.TONInflow = round2(act.TONInflow)
	act.TONOutflow = round2(act.TONOutflow)
	act.TONNetFlow = round2(act.TONInflow - act.TONOutflow)
	if oldestTS > 0 {
		act.OldestEventAt = time.Unix(oldestTS, 0).UTC().Format(time.RFC3339)
	}
	if newestTS > 0 {
		act.NewestEventAt = time.Unix(newestTS, 0).UTC().Format(time.RFC3339)
	}

	return econ, act, timeline
}

func buildTelegramIdentity(
	detail *tonapi.AccountFullDetail,
	backresolve []string,
	usernames []WalletUsernameAsset,
	numbers []WalletNumberAsset,
) WalletTelegramIdentity {
	if backresolve == nil {
		backresolve = []string{}
	}
	id := WalletTelegramIdentity{
		PrimaryName:        strings.TrimSpace(detail.Name),
		AvatarURL:          strings.TrimSpace(detail.Icon),
		BackresolveDomains: backresolve,
		RegisteredAccounts: []TelegramHandleStatus{},
		ActiveNumbersLinks: []string{},
	}

	for _, u := range usernames {
		if u.Probed {
			id.ProbedUsernamesCnt++
			if u.IsRegistered {
				id.RegisteredCount++
				id.TotalAudienceReach += u.TelegramMembers
				id.RegisteredAccounts = append(id.RegisteredAccounts, TelegramHandleStatus{
					Username:     u.Username,
					Probed:       true,
					IsRegistered: true,
					EntityType:   u.TelegramType,
					DisplayTitle: u.TelegramTitle,
					MembersCount: u.TelegramMembers,
					IsVerified:   u.TelegramVerified,
					AvatarURL:    u.TelegramAvatar,
					Bio:          u.TelegramBio,
					TelegramURL:  u.TelegramURL,
				})
				if id.AvatarURL == "" && u.TelegramAvatar != "" {
					id.AvatarURL = u.TelegramAvatar
				}
			} else {
				id.IdleUsernamesCount++
			}
		}
	}

	for i, n := range numbers {
		if i >= 12 {
			break
		}
		id.ActiveNumbersLinks = append(id.ActiveNumbersLinks, n.TelegramURL)
	}

	return id
}

func computeCollectorProfile(
	summary WalletNetWorthSummary,
	econ WalletTelegramEconomy,
	identity WalletTelegramIdentity,
	usernames []WalletUsernameAsset,
	numbers []WalletNumberAsset,
	gifts []WalletGiftAsset,
	domains []WalletTonDomainAsset,
	act WalletActivityStats,
	sec *tonapi.WalletSecurityAudit,
) (string, []string) {
	tier := "EXPLORER"
	switch {
	case summary.TotalNetWorthTON >= 50000:
		tier = "MEGA_WHALE"
	case summary.TotalNetWorthTON >= 10000:
		tier = "WHALE"
	case summary.TotalNetWorthTON >= 2500:
		tier = "SHARK"
	case summary.TotalNetWorthTON >= 500:
		tier = "DOLPHIN"
	case summary.TotalNFTsCount >= 3:
		tier = "COLLECTOR"
	}

	var badges []string
	if tier == "MEGA_WHALE" || tier == "WHALE" || tier == "SHARK" {
		badges = append(badges, tier)
	}

	for _, n := range numbers {
		if n.IsGenesis {
			badges = append(badges, "GENESIS_888_HOLDER")
			break
		}
	}
	for _, u := range usernames {
		if u.Length == 4 {
			badges = append(badges, "FOUR_LETTER_ELITE")
			break
		}
	}
	if len(gifts) >= 25 {
		badges = append(badges, "GIFT_WHALE")
	} else if len(gifts) >= 5 {
		badges = append(badges, "GIFT_COLLECTOR")
	}
	if econ.Ads.TopupCount > 0 {
		badges = append(badges, "TELEGRAM_ADVERTISER")
	}
	if econ.CreatorRevenue.ChannelCount > 0 || econ.CreatorRevenue.BotCount > 0 {
		badges = append(badges, "TELEGRAM_CREATOR")
	}
	if econ.Stars.TotalStars >= 5000 {
		badges = append(badges, "STARS_POWER_USER")
	}
	if econ.Premium.TotalMonths >= 12 {
		badges = append(badges, "PREMIUM_PATRON")
	}
	if identity.TotalAudienceReach >= 10000 {
		badges = append(badges, "CHANNEL_EMPIRE")
	}
	if len(domains) > 0 {
		badges = append(badges, "TON_DNS_PIONEER")
	}
	if summary.StakedTON >= 50 {
		badges = append(badges, "TON_STAKER")
	}
	if act.SwapsCount >= 5 {
		badges = append(badges, "DEFI_TRADER")
	}
	if sec != nil && sec.SecurityLevel == "critical" {
		badges = append(badges, "SECURITY_ALERT")
	}

	if badges == nil {
		badges = []string{}
	}
	return tier, badges
}

// ── Small Helpers ──────────────────────────────────────────────────────────

func appendTimeline(list []WalletTimelineEntry, entry WalletTimelineEntry) []WalletTimelineEntry {
	if len(list) >= 45 {
		return list
	}
	return append(list, entry)
}

func extractRefCode(comment string) string {
	if m := reRefCode.FindStringSubmatch(comment); len(m) >= 2 {
		return "Ref#" + m[1]
	}
	return ""
}

func parseNanoPriceTON(p tonapi.Price) float64 {
	v, err := strconv.ParseFloat(p.Value, 64)
	if err != nil || v <= 0 {
		return 0
	}
	tok := strings.ToLower(strings.TrimSpace(p.TokenName))
	if tok == "" || tok == "ton" || tok == "nanoton" {
		return v / 1e9
	}
	return v
}

func shortAddr(addr string) string {
	if len(addr) <= 12 {
		return addr
	}
	return addr[:6] + "..." + addr[len(addr)-4:]
}

func truncateStr(s string, maxLen int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func roundPriceClean(val float64) float64 {
	if val >= 10000 {
		return math.Round(val/100.0) * 100.0
	}
	if val >= 1000 {
		return math.Round(val/10.0) * 10.0
	}
	if val >= 100 {
		return math.Round(val)
	}
	return math.Round(val*10.0) / 10.0
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
