export interface WalletSecurityAudit {
	address: string;
	resolved_from?: string;
	status: string;
	balance_ton: number;
	wallet_version: string;
	interfaces?: string[];
	is_scam: boolean;
	signature_allowed?: boolean;
	has_extensions: boolean;
	extensions_count: number;
	extensions?: string[];
	security_level: 'safe' | 'caution' | 'critical' | 'uninit';
	risk_flags?: string[];
	checked_at?: string;
}

export interface WalletNetWorthSummary {
	total_net_worth_ton: number;
	total_net_worth_usd: number;
	liquid_ton: number;
	liquid_ton_usd: number;
	staked_ton: number;
	staked_ton_usd: number;
	jettons_usd: number;
	jettons_ton: number;
	usernames_count: number;
	usernames_ton: number;
	usernames_usd: number;
	numbers_count: number;
	numbers_ton: number;
	numbers_usd: number;
	gifts_count: number;
	gifts_ton: number;
	gifts_usd: number;
	ton_domains_count: number;
	other_nfts_count: number;
	total_nfts_count: number;
	collectibles_ton: number;
	collectibles_usd: number;
	listed_for_sale_count: number;
}

export interface TelegramHandleStatus {
	username: string;
	probed: boolean;
	is_registered: boolean;
	entity_type: 'user' | 'channel' | 'group' | 'bot' | 'unassigned' | 'unknown';
	display_title?: string;
	extra_text?: string;
	members_count?: number;
	is_verified: boolean;
	avatar_url?: string;
	bio?: string;
	telegram_url: string;
}

export interface WalletTelegramIdentity {
	primary_name?: string;
	avatar_url?: string;
	backresolve_domains: string[];
	registered_accounts: TelegramHandleStatus[];
	registered_count: number;
	idle_usernames_count: number;
	probed_usernames_count: number;
	total_audience_reach: number;
	active_numbers_links: string[];
}

export interface WalletUsernameAsset {
	username: string;
	nft_address: string;
	length: number;
	estimated_ton: number;
	estimated_usd: number;
	last_sale_ton?: number;
	on_sale: boolean;
	sale_price_ton?: number;
	market_name?: string;
	is_primary_dns: boolean;
	probed: boolean;
	is_registered: boolean;
	telegram_type: 'user' | 'channel' | 'group' | 'bot' | 'unassigned' | 'unknown';
	telegram_title?: string;
	telegram_members?: number;
	telegram_verified: boolean;
	telegram_avatar?: string;
	telegram_bio?: string;
	fragment_url: string;
	telegram_url: string;
}

export interface WalletNumberAsset {
	number: string;
	display_number: string;
	nft_address: string;
	is_genesis: boolean;
	tier: string;
	club: string;
	color: string;
	rarity_score: number;
	global_rank: number;
	estimated_ton: number;
	estimated_usd: number;
	on_sale: boolean;
	sale_price_ton?: number;
	market_name?: string;
	telegram_url: string;
	fragment_url: string;
}

export interface WalletGiftAsset {
	slug: string;
	name: string;
	collection_name: string;
	model_id: string;
	serial_number: number;
	nft_address: string;
	model_trait?: string;
	backdrop_trait?: string;
	symbol_trait?: string;
	image_url?: string;
	is_black_backdrop: boolean;
	is_elite_serial: boolean;
	estimated_ton: number;
	estimated_usd: number;
	floor_ton: number;
	on_sale: boolean;
	sale_price_ton?: number;
	market_name?: string;
	telegram_nft_url: string;
}

export interface WalletTonDomainAsset {
	domain: string;
	nft_address: string;
	on_sale: boolean;
	sale_price_ton?: number;
	is_primary_dns: boolean;
}

export interface WalletOtherNFTAsset {
	name: string;
	collection_name: string;
	nft_address: string;
	image_url?: string;
	verified: boolean;
	on_sale: boolean;
	sale_price_ton?: number;
}

export interface WalletNFTCollectionGroup {
	collection_name: string;
	count: number;
	sample_image?: string;
	verified: boolean;
}

export interface WalletTokenHolding {
	symbol: string;
	name: string;
	address: string;
	balance: number;
	price_usd: number;
	value_usd: number;
	diff_24h?: string;
	image_url?: string;
	verification: string;
}

export interface WalletStakingHolding {
	pool_address: string;
	amount_ton: number;
	pending_deposit_ton: number;
	pending_withdraw_ton: number;
	ready_withdraw_ton: number;
	total_ton: number;
	total_usd: number;
}

export interface StarsPurchaseItem {
	stars: number;
	amount_ton: number;
	amount_usd: number;
	timestamp: string;
	ref_code?: string;
	event_id: string;
}

export interface PremiumPurchaseItem {
	months: number;
	plan_label: string;
	amount_ton: number;
	amount_usd: number;
	timestamp: string;
	ref_code?: string;
	event_id: string;
}

export interface AdsTopupItem {
	amount_ton: number;
	amount_usd: number;
	timestamp: string;
	ref_code?: string;
	event_id: string;
}

export interface CreatorPayoutItem {
	source: 'channel' | 'bot' | 'user';
	amount_ton: number;
	amount_usd: number;
	timestamp: string;
	ref_code?: string;
	event_id: string;
}

export interface FragmentSoldAssetItem {
	asset: string;
	amount_ton: number;
	amount_usd: number;
	timestamp: string;
	event_id: string;
}

export interface WalletTelegramEconomy {
	stars: {
		total_stars: number;
		purchase_count: number;
		total_ton: number;
		total_usd: number;
		avg_stars_per_purchase: number;
		last_purchase_at?: string;
		history: StarsPurchaseItem[];
	};
	premium: {
		purchase_count: number;
		total_months: number;
		count_3m: number;
		count_6m: number;
		count_12m: number;
		total_ton: number;
		total_usd: number;
		last_purchase_at?: string;
		history: PremiumPurchaseItem[];
	};
	ads: {
		topup_count: number;
		total_ton: number;
		total_usd: number;
		largest_topup_ton: number;
		last_topup_at?: string;
		history: AdsTopupItem[];
	};
	creator_revenue: {
		total_count: number;
		total_ton: number;
		total_usd: number;
		channel_count: number;
		channel_ton: number;
		bot_count: number;
		bot_ton: number;
		user_reward_count: number;
		user_reward_ton: number;
		last_payout_at?: string;
		history: CreatorPayoutItem[];
	};
	fragment_trading: {
		auction_sales_count: number;
		auction_sales_ton: number;
		auction_bids_count: number;
		auction_bids_ton: number;
		nft_buys_count: number;
		nft_buys_ton: number;
		nft_sells_count: number;
		nft_sells_ton: number;
		gift_mints_count: number;
		gift_mints_ton: number;
		sold_assets: FragmentSoldAssetItem[];
	};
	total_spent_ton: number;
	total_spent_usd: number;
	total_earned_ton: number;
	total_earned_usd: number;
}

export interface WalletActivityStats {
	events_scanned: number;
	has_more_events: boolean;
	active_days: number;
	oldest_event_at?: string;
	newest_event_at?: string;
	ton_inflow: number;
	ton_outflow: number;
	ton_net_flow: number;
	swaps_count: number;
	stake_ops_count: number;
	nft_transfers_count: number;
	scam_events_filtered: number;
}

export interface WalletTimelineEntry {
	event_id: string;
	category:
		| 'stars'
		| 'premium'
		| 'ads'
		| 'creator_reward'
		| 'auction_sale'
		| 'auction_bid'
		| 'nft_purchase'
		| 'gift_mint'
		| 'swap'
		| 'stake'
		| 'nft_transfer'
		| 'ton_transfer';
	direction: 'in' | 'out' | 'neutral';
	title: string;
	subtitle?: string;
	amount_ton?: number;
	amount_usd?: number;
	timestamp: string;
}

export interface WalletIntelResponse {
	address: string;
	bounceable_address: string;
	raw_address: string;
	resolved_from?: string;
	resolved_type: string;
	status: string;
	wallet_version: string;
	interfaces: string[];
	is_wallet: boolean;
	is_scam: boolean;
	last_activity_at?: string;
	ton_usd_rate: number;
	scanned_at: string;
	cache_hit: boolean;
	summary: WalletNetWorthSummary;
	telegram_identity: WalletTelegramIdentity;
	security?: WalletSecurityAudit;
	telegram_economy: WalletTelegramEconomy;
	usernames: WalletUsernameAsset[];
	numbers: WalletNumberAsset[];
	gifts: WalletGiftAsset[];
	ton_domains: WalletTonDomainAsset[];
	other_nfts: WalletOtherNFTAsset[];
	other_nft_groups: WalletNFTCollectionGroup[];
	tokens: WalletTokenHolding[];
	staking_pools: WalletStakingHolding[];
	activity: WalletActivityStats;
	timeline: WalletTimelineEntry[];
	collector_tier: string;
	badges: string[];
	spam_nfts_filtered: number;
	spam_tokens_hidden: number;
	nfts_truncated: boolean;
}
