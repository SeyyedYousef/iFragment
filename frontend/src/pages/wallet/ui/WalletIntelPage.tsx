import { useLocation, useNavigate } from '@solidjs/router';
import {
	type Component,
	createEffect,
	createMemo,
	createSignal,
	For,
	onMount,
	Show,
} from 'solid-js';
import {
	type WalletGiftAsset,
	type WalletIntelResponse,
	type WalletNumberAsset,
	type WalletTimelineEntry,
	type WalletUsernameAsset,
	walletApi,
} from '@/entities/wallet/index.js';
import { isRtl } from '@/shared/i18n/index.js';
import { layaT, WALLET_SHIELD_I18N, WALLET_XRAY_I18N } from '@/shared/i18n/laya-i18n.js';
import { haptic } from '@/shared/lib/haptic.js';
import { useTelegramBackButton } from '@/shared/lib/useTelegramBackButton.js';
import { TonAmount, TonIcon } from '@/shared/ui/fragment/FragmentPrimitives.js';
import { formatEnNumber, formatEnUsd } from '@/widgets/hero-tabs/homeMarketData.js';

type WalletTab = 'overview' | 'usernames' | 'numbers' | 'gifts' | 'assets' | 'timeline';
type UsernameFilter = 'all' | 'registered' | 'idle' | 'sale' | '4char';
type NumberFilter = 'all' | 'genesis' | 'elite' | 'sale';
type GiftFilter = 'all' | 'black' | 'elite' | 'sale';
type TimelineFilter = 'all' | 'stars' | 'premium' | 'ads' | 'creator_reward' | 'fragment' | 'defi';

const TIER_STYLES: Record<string, { bg: string; text: string; label: string }> = {
	MEGA_WHALE: { bg: 'bg-[#ff9953]/18', text: 'text-[#ffb366]', label: 'MEGA WHALE' },
	WHALE: { bg: 'bg-[#4db2ff]/18', text: 'text-[#4db2ff]', label: 'WHALE' },
	SHARK: { bg: 'bg-[#a78bfa]/18', text: 'text-[#c4b5fd]', label: 'SHARK' },
	DOLPHIN: { bg: 'bg-[#5aec8c]/15', text: 'text-[#5aec8c]', label: 'DOLPHIN' },
	COLLECTOR: { bg: 'bg-[#38bdf8]/15', text: 'text-[#38bdf8]', label: 'COLLECTOR' },
	EXPLORER: { bg: 'bg-white/10', text: 'text-[#c7d0d9]', label: 'EXPLORER' },
};

const BADGE_LABELS: Record<string, { icon: string; color: string; text: string }> = {
	MEGA_WHALE: { icon: 'diamond', color: '#ffb366', text: 'Mega Whale' },
	WHALE: { icon: 'waves', color: '#4db2ff', text: 'TON Whale' },
	SHARK: { icon: 'trending_up', color: '#c4b5fd', text: 'Shark' },
	GENESIS_888_HOLDER: { icon: 'looks_4', color: '#5aec8c', text: 'Genesis +888' },
	FOUR_LETTER_ELITE: { icon: 'alternate_email', color: '#4db2ff', text: '4-Char Elite' },
	GIFT_WHALE: { icon: 'featured_seasonal_and_gifts', color: '#ff9953', text: 'Gift Whale' },
	GIFT_COLLECTOR: { icon: 'redeem', color: '#ff9953', text: 'Gift Collector' },
	TELEGRAM_ADVERTISER: { icon: 'campaign', color: '#38bdf8', text: 'TG Advertiser' },
	TELEGRAM_CREATOR: { icon: 'monetization_on', color: '#5aec8c', text: 'TG Creator' },
	STARS_POWER_USER: { icon: 'star', color: '#facc15', text: 'Stars Power User' },
	PREMIUM_PATRON: { icon: 'workspace_premium', color: '#c084fc', text: 'Premium Patron' },
	CHANNEL_EMPIRE: { icon: 'groups', color: '#4db2ff', text: 'Channel Empire' },
	TON_DNS_PIONEER: { icon: 'language', color: '#5aec8c', text: '.ton Pioneer' },
	TON_STAKER: { icon: 'savings', color: '#34d399', text: 'TON Staker' },
	DEFI_TRADER: { icon: 'swap_horiz', color: '#60a5fa', text: 'DeFi Trader' },
	SECURITY_ALERT: { icon: 'gpp_bad', color: '#ff5863', text: 'Security Alert' },
};

const shortAddr = (addr: string) =>
	addr.length > 16 ? `${addr.slice(0, 8)}...${addr.slice(-6)}` : addr;

const formatShortDate = (iso?: string) => {
	if (!iso) return '';
	const d = new Date(iso);
	if (Number.isNaN(d.getTime())) return '';
	return d.toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: '2-digit' });
};

const formatDateTime = (iso?: string) => {
	if (!iso) return '';
	const d = new Date(iso);
	if (Number.isNaN(d.getTime())) return '';
	return d.toLocaleString('en-US', {
		month: 'short',
		day: 'numeric',
		hour: '2-digit',
		minute: '2-digit',
	});
};

const entityTypeLabel = (type: string) => {
	switch (type) {
		case 'channel':
			return layaT(WALLET_XRAY_I18N.typeChannel);
		case 'group':
			return layaT(WALLET_XRAY_I18N.typeGroup);
		case 'bot':
			return layaT(WALLET_XRAY_I18N.typeBot);
		case 'user':
			return layaT(WALLET_XRAY_I18N.typeUser);
		default:
			return layaT(WALLET_XRAY_I18N.typeUnassigned);
	}
};

const entityTypeColor = (type: string) => {
	switch (type) {
		case 'channel':
			return '#4db2ff';
		case 'group':
			return '#5aec8c';
		case 'bot':
			return '#c084fc';
		case 'user':
			return '#38bdf8';
		default:
			return '#8c9aa9';
	}
};

export const WalletIntelPage: Component = () => {
	useTelegramBackButton(-1);
	const location = useLocation();
	const navigate = useNavigate();

	const [inputQuery, setInputQuery] = createSignal('');
	const [loading, setLoading] = createSignal(false);
	const [errorMsg, setErrorMsg] = createSignal<string | null>(null);
	const [data, setData] = createSignal<WalletIntelResponse | null>(null);
	const [activeTab, setActiveTab] = createSignal<WalletTab>('overview');
	const [copiedAddr, setCopiedAddr] = createSignal(false);

	// Sub-tab filters
	const [usernameSearch, setUsernameSearch] = createSignal('');
	const [usernameFilter, setUsernameFilter] = createSignal<UsernameFilter>('all');
	const [numberFilter, setNumberFilter] = createSignal<NumberFilter>('all');
	const [giftFilter, setGiftFilter] = createSignal<GiftFilter>('all');
	const [timelineFilter, setTimelineFilter] = createSignal<TimelineFilter>('all');

	// Expandable economy logs
	const [openEconLog, setOpenEconLog] = createSignal<
		'stars' | 'premium' | 'ads' | 'creator' | null
	>(null);

	let lastScannedQuery = '';

	const runScan = async (target: string, updateUrl = true) => {
		const clean = target.trim();
		if (!clean) return;
		lastScannedQuery = clean;
		setInputQuery(clean);
		setLoading(true);
		setErrorMsg(null);
		setOpenEconLog(null);

		if (updateUrl) {
			const params = new URLSearchParams(location.search);
			if (params.get('address') !== clean) {
				navigate(`/wallet?address=${encodeURIComponent(clean)}`, { replace: true });
			}
		}

		try {
			const res = await walletApi.getIntel(clean);
			setData(res);
			try {
				haptic.notify('success');
			} catch {}
		} catch (err: unknown) {
			const axiosErr = err as { response?: { data?: { error?: string } }; message?: string };
			setErrorMsg(
				axiosErr?.response?.data?.error || axiosErr?.message || 'Failed to scan TON wallet.',
			);
			setData(null);
			try {
				haptic.notify('error');
			} catch {}
		} finally {
			setLoading(false);
		}
	};

	onMount(() => {
		const params = new URLSearchParams(location.search);
		const q = params.get('address') || params.get('q') || params.get('u') || '';
		if (q.trim()) {
			void runScan(q.trim(), false);
		}
	});

	createEffect(() => {
		const params = new URLSearchParams(location.search);
		const q = (params.get('address') || params.get('q') || '').trim();
		if (q && q !== lastScannedQuery) {
			void runScan(q, false);
		}
	});

	const handleSubmit = (e: Event) => {
		e.preventDefault();
		if (!inputQuery().trim()) return;
		try {
			haptic.impact('medium');
		} catch {}
		void runScan(inputQuery().trim(), true);
	};

	const copyAddress = async (addr: string) => {
		try {
			await navigator.clipboard.writeText(addr);
			setCopiedAddr(true);
			haptic.selection();
			setTimeout(() => setCopiedAddr(false), 1800);
		} catch {}
	};

	const filteredUsernames = createMemo<WalletUsernameAsset[]>(() => {
		const list = data()?.usernames || [];
		const q = usernameSearch().trim().toLowerCase().replace(/^@/, '');
		const f = usernameFilter();
		return list.filter((u) => {
			if (
				q &&
				!u.username.toLowerCase().includes(q) &&
				!(u.telegram_title || '').toLowerCase().includes(q)
			) {
				return false;
			}
			if (f === 'registered') return u.is_registered;
			if (f === 'idle') return u.probed && !u.is_registered;
			if (f === 'sale') return u.on_sale;
			if (f === '4char') return u.length === 4;
			return true;
		});
	});

	const filteredNumbers = createMemo<WalletNumberAsset[]>(() => {
		const list = data()?.numbers || [];
		const f = numberFilter();
		return list.filter((n) => {
			if (f === 'genesis') return n.is_genesis;
			if (f === 'elite') return n.tier === 'GENESIS' || n.tier === 'GRAIL' || n.tier === 'APEX';
			if (f === 'sale') return n.on_sale;
			return true;
		});
	});

	const filteredGifts = createMemo<WalletGiftAsset[]>(() => {
		const list = data()?.gifts || [];
		const f = giftFilter();
		return list.filter((g) => {
			if (f === 'black') return g.is_black_backdrop;
			if (f === 'elite') return g.is_elite_serial;
			if (f === 'sale') return g.on_sale;
			return true;
		});
	});

	const filteredTimeline = createMemo<WalletTimelineEntry[]>(() => {
		const list = data()?.timeline || [];
		const f = timelineFilter();
		if (f === 'all') return list;
		if (f === 'fragment') {
			return list.filter((e) =>
				['auction_sale', 'auction_bid', 'nft_purchase', 'gift_mint'].includes(e.category),
			);
		}
		if (f === 'defi') {
			return list.filter((e) => ['swap', 'stake', 'ton_transfer'].includes(e.category));
		}
		return list.filter((e) => e.category === f);
	});

	const allocationSegments = createMemo(() => {
		const w = data();
		if (!w || w.summary.total_net_worth_ton <= 0) return [];
		const total = w.summary.total_net_worth_ton;
		const segs = [
			{ key: 'liquid', ton: w.summary.liquid_ton, color: '#38bdf8' },
			{ key: 'staked', ton: w.summary.staked_ton, color: '#34d399' },
			{ key: 'jettons', ton: w.summary.jettons_ton, color: '#a78bfa' },
			{ key: 'usernames', ton: w.summary.usernames_ton, color: '#4db2ff' },
			{ key: 'numbers', ton: w.summary.numbers_ton, color: '#5aec8c' },
			{ key: 'gifts', ton: w.summary.gifts_ton, color: '#ff9953' },
		].filter((s) => s.ton > 0);
		return segs.map((s) => ({
			...s,
			pct: Math.max(2, (s.ton / total) * 100),
		}));
	});

	const timelineStyle = (cat: WalletTimelineEntry['category']) => {
		switch (cat) {
			case 'stars':
				return { icon: 'star', color: '#facc15' };
			case 'premium':
				return { icon: 'workspace_premium', color: '#c084fc' };
			case 'ads':
				return { icon: 'campaign', color: '#38bdf8' };
			case 'creator_reward':
				return { icon: 'monetization_on', color: '#5aec8c' };
			case 'auction_sale':
				return { icon: 'gavel', color: '#5aec8c' };
			case 'auction_bid':
				return { icon: 'local_fire_department', color: '#ff9953' };
			case 'nft_purchase':
				return { icon: 'shopping_bag', color: '#4db2ff' };
			case 'gift_mint':
				return { icon: 'redeem', color: '#ff9953' };
			case 'swap':
				return { icon: 'swap_horiz', color: '#60a5fa' };
			case 'stake':
				return { icon: 'savings', color: '#34d399' };
			default:
				return { icon: 'sync_alt', color: '#8c9aa9' };
		}
	};

	const DEMO_TARGETS = [
		{ label: '@zv_crypto', value: 'zv_crypto' },
		{ label: 'durov.ton', value: 'durov.ton' },
		{ label: '@news', value: 'news' },
	];

	return (
		<div
			class="frag-canvas min-h-screen pb-32 text-white font-frag-sans relative overflow-x-clip"
			dir={isRtl() ? 'rtl' : 'ltr'}
		>
			<div class="max-w-4xl mx-auto px-3 sm:px-4 pt-3 flex flex-col gap-3.5">
				{/* Top Bar & Universal Search */}
				<div class="frag-card p-3.5 sm:p-4 flex flex-col gap-3">
					<div class="flex items-center justify-between gap-2">
						<div class="flex items-center gap-2 min-w-0">
							<button
								type="button"
								onClick={() => navigate('/')}
								aria-label="Back"
								class="w-8 h-8 rounded-[8px] bg-[#242e38] hover:bg-[#2d3945] flex items-center justify-center text-[#c7d0d9] hover:text-white transition-colors shrink-0 cursor-pointer"
							>
								<span class="material-symbols-outlined text-[18px]">
									{isRtl() ? 'arrow_forward' : 'arrow_back'}
								</span>
							</button>
							<div class="min-w-0">
								<h1 class="text-[16px] sm:text-[18px] font-bold text-white truncate flex items-center gap-1.5">
									<span class="material-symbols-outlined text-[20px] text-[#4db2ff]">
										account_balance_wallet
									</span>
									<span>{layaT(WALLET_XRAY_I18N.pageTitle)}</span>
								</h1>
								<p class="text-[11.5px] text-[#8c9aa9] leading-[1.4] mt-0.5">
									{layaT(WALLET_XRAY_I18N.pageSubtitle)}
								</p>
							</div>
						</div>
					</div>

					<form onSubmit={handleSubmit} class="w-full">
						<div class="w-full bg-[#242e38] hover:bg-[#293440] focus-within:bg-[#293440] rounded-[10px] p-1.5 flex items-center gap-1.5 transition-colors border border-white/[0.06]">
							<span class="material-symbols-outlined text-[18px] text-[#8c9aa9] ps-2 shrink-0">
								search
							</span>
							<input
								type="text"
								value={inputQuery()}
								onInput={(e) => setInputQuery(e.currentTarget.value)}
								placeholder={layaT(WALLET_XRAY_I18N.searchPlaceholder)}
								dir={inputQuery() ? 'ltr' : isRtl() ? 'rtl' : 'ltr'}
								class="flex-1 min-w-0 bg-transparent text-white text-[13px] font-mono placeholder:font-frag-sans placeholder:text-[#8a98a6] focus:outline-none py-1.5 px-1"
								autocomplete="off"
								autocapitalize="off"
								spellcheck={false}
							/>
							<button
								type="submit"
								disabled={loading() || !inputQuery().trim()}
								class="frag-btn-primary px-4 h-9 rounded-[8px] text-[12.5px] font-semibold shrink-0 disabled:opacity-50 cursor-pointer flex items-center gap-1.5"
							>
								<Show when={loading()}>
									<span class="w-3.5 h-3.5 rounded-full border-2 border-white/30 border-t-white animate-spin" />
								</Show>
								<span>
									{loading() ? layaT(WALLET_XRAY_I18N.scanning) : layaT(WALLET_XRAY_I18N.scanBtn)}
								</span>
							</button>
						</div>
					</form>

					<Show when={errorMsg()}>
						<div class="rounded-[8px] bg-[#ff5863]/12 border border-[#ff5863]/30 px-3 py-2 text-[12px] text-[#ff7a84] flex items-center gap-2">
							<span class="material-symbols-outlined text-[16px] shrink-0">error</span>
							<span>{errorMsg()}</span>
						</div>
					</Show>
				</div>

				{/* Empty Initial State */}
				<Show when={!data() && !loading()}>
					<div class="frag-card p-6 flex flex-col items-center text-center gap-3">
						<div class="w-14 h-14 rounded-2xl bg-[#4db2ff]/12 border border-[#4db2ff]/25 flex items-center justify-center">
							<span class="material-symbols-outlined text-[30px] text-[#4db2ff]">radar</span>
						</div>
						<h2 class="text-[15px] font-semibold text-white">
							{layaT(WALLET_XRAY_I18N.emptyWalletPromptTitle)}
						</h2>
						<div class="flex flex-wrap items-center justify-center gap-2 mt-1">
							<span class="text-[11.5px] text-[#8c9aa9]">
								{layaT(WALLET_XRAY_I18N.tryWhaleExamples)}
							</span>
							<For each={DEMO_TARGETS}>
								{(ex) => (
									<button
										type="button"
										onClick={() => void runScan(ex.value, true)}
										class="px-3 py-1 rounded-[7px] bg-[#242e38] hover:bg-[#2e3a47] text-[#4db2ff] text-[12px] font-mono font-semibold transition-colors cursor-pointer"
										dir="ltr"
									>
										{ex.label}
									</button>
								)}
							</For>
						</div>
					</div>
				</Show>

				{/* Loading Skeleton */}
				<Show when={loading() && !data()}>
					<div class="frag-card p-5 flex flex-col gap-4 animate-pulse">
						<div class="flex items-center gap-3">
							<div class="w-12 h-12 rounded-full bg-[#242e38]" />
							<div class="flex-1 flex flex-col gap-2">
								<div class="h-4 w-44 rounded bg-[#242e38]" />
								<div class="h-3 w-64 rounded bg-[#242e38]" />
							</div>
						</div>
						<div class="h-16 w-full rounded-[10px] bg-[#242e38]" />
						<div class="grid grid-cols-3 gap-2">
							<div class="h-16 rounded-[8px] bg-[#242e38]" />
							<div class="h-16 rounded-[8px] bg-[#242e38]" />
							<div class="h-16 rounded-[8px] bg-[#242e38]" />
						</div>
					</div>
				</Show>

				{/* Full Wallet Intelligence Dashboard */}
				<Show when={data()}>
					{(w) => {
						const tierMeta = () => TIER_STYLES[w().collector_tier] || TIER_STYLES.EXPLORER;
						const secLevel = () => w().security?.security_level || 'safe';
						const secColor = () =>
							secLevel() === 'critical'
								? '#ff5863'
								: secLevel() === 'caution'
									? '#ff9953'
									: secLevel() === 'safe'
										? '#5aec8c'
										: '#8c9aa9';

						return (
							<>
								{/* 1. HERO IDENTITY & NET WORTH CARD */}
								<div class="frag-card p-4 flex flex-col gap-3.5">
									{/* Identity Row */}
									<div class="flex flex-wrap items-start justify-between gap-3">
										<div class="flex items-center gap-3 min-w-0">
											<Show
												when={w().telegram_identity.avatar_url}
												fallback={
													<div class="w-12 h-12 rounded-full bg-gradient-to-br from-[#4db2ff]/30 to-[#5aec8c]/20 border border-[#4db2ff]/30 flex items-center justify-center shrink-0">
														<span class="material-symbols-outlined text-[24px] text-[#4db2ff]">
															account_balance_wallet
														</span>
													</div>
												}
											>
												<img
													src={w().telegram_identity.avatar_url}
													alt={w().telegram_identity.primary_name || w().address}
													class="w-12 h-12 rounded-full object-cover border border-white/15 shrink-0"
												/>
											</Show>

											<div class="min-w-0">
												<div class="flex flex-wrap items-center gap-1.5">
													<span
														class="text-[16px] font-bold text-white truncate max-w-[220px]"
														dir="ltr"
													>
														{w().telegram_identity.primary_name || shortAddr(w().address)}
													</span>
													<span
														class={`px-2 py-0.5 rounded-[5px] text-[10px] font-bold tracking-wide ${tierMeta().bg} ${tierMeta().text}`}
													>
														{tierMeta().label}
													</span>
													<span
														class="px-2 py-0.5 rounded-[5px] text-[10px] font-semibold inline-flex items-center gap-0.5"
														style={{
															color: secColor(),
															'background-color': `${secColor()}1a`,
														}}
													>
														<span class="material-symbols-outlined text-[12px]">
															{secLevel() === 'critical'
																? 'gpp_bad'
																: secLevel() === 'caution'
																	? 'gpp_maybe'
																	: 'verified_user'}
														</span>
														<span>{secLevel().toUpperCase()}</span>
													</span>
												</div>

												<div
													class="flex flex-wrap items-center gap-2 mt-1 text-[11.5px] text-[#8c9aa9]"
													dir="ltr"
												>
													<button
														type="button"
														onClick={() => void copyAddress(w().address)}
														class="font-mono hover:text-white inline-flex items-center gap-1 transition-colors cursor-pointer"
													>
														<span>{shortAddr(w().address)}</span>
														<span class="material-symbols-outlined text-[13px] text-[#4db2ff]">
															{copiedAddr() ? 'check' : 'content_copy'}
														</span>
														<Show when={copiedAddr()}>
															<span class="text-[#5aec8c] text-[10.5px]">
																{layaT(WALLET_XRAY_I18N.copied)}
															</span>
														</Show>
													</button>
													<span>•</span>
													<span class="uppercase font-mono text-[10.5px] text-[#c7d0d9]">
														{w().wallet_version.replace(/^wallet_/i, 'Wallet ')}
													</span>
													<Show when={w().resolved_from}>
														<span>•</span>
														<span class="text-[#4db2ff]">via {w().resolved_from}</span>
													</Show>
												</div>
											</div>
										</div>

										<div class="flex items-center gap-1.5 shrink-0" dir="ltr">
											<a
												href={`https://tonviewer.com/${encodeURIComponent(w().address)}`}
												target="_blank"
												rel="noreferrer"
												class="px-2.5 h-8 rounded-[7px] bg-[#242e38] hover:bg-[#2e3a47] text-[11.5px] font-semibold text-[#4db2ff] inline-flex items-center gap-1 transition-colors"
											>
												<span>Tonviewer</span>
												<span class="material-symbols-outlined text-[13px]">north_east</span>
											</a>
										</div>
									</div>

									{/* Archetype Badges Strip */}
									<Show when={(w().badges || []).length > 0}>
										<div class="flex flex-wrap gap-1.5">
											<For each={w().badges}>
												{(b) => {
													const meta = BADGE_LABELS[b] || {
														icon: 'verified',
														color: '#4db2ff',
														text: b.replace(/_/g, ' '),
													};
													return (
														<span
															class="px-2 py-0.5 rounded-[6px] text-[11px] font-semibold inline-flex items-center gap-1 border"
															style={{
																color: meta.color,
																'background-color': `${meta.color}14`,
																'border-color': `${meta.color}30`,
															}}
														>
															<span class="material-symbols-outlined text-[13px]">{meta.icon}</span>
															<span>{meta.text}</span>
														</span>
													);
												}}
											</For>
										</div>
									</Show>

									{/* Net Worth Hero Panel + Allocation Bar */}
									<div class="bg-[#1a2026] rounded-[10px] p-3.5 border border-white/[0.05] flex flex-col gap-3">
										<div class="flex flex-wrap items-center justify-between gap-2">
											<div class="flex flex-col">
												<span class="text-[11.5px] text-[#8c9aa9]">
													{layaT(WALLET_XRAY_I18N.netWorth)}
												</span>
												<span class="text-[11px] text-[#4db2ff] mt-0.5 font-mono" dir="ltr">
													1 TON = ${formatEnUsd(w().ton_usd_rate, 2)} •{' '}
													{formatEnNumber(w().summary.total_nfts_count, 0)} NFTs
												</span>
											</div>
											<TonAmount
												value={formatEnNumber(w().summary.total_net_worth_ton, 2)}
												usd={`$${formatEnUsd(w().summary.total_net_worth_usd, 0)}`}
												size="lg"
												class="items-end"
											/>
										</div>

										{/* Multi-segment Allocation Bar */}
										<Show when={allocationSegments().length > 0}>
											<div class="w-full h-2 rounded-full bg-[#242e38] overflow-hidden flex gap-[2px]">
												<For each={allocationSegments()}>
													{(seg) => (
														<div
															class="h-full rounded-full transition-all"
															style={{
																width: `${seg.pct}%`,
																'background-color': seg.color,
															}}
														/>
													)}
												</For>
											</div>
										</Show>

										{/* 6-Card Core Telemetry Strip */}
										<div class="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-6 gap-2">
											<div class="bg-[#242e38] rounded-[7px] px-2.5 py-2 flex flex-col gap-0.5">
												<span class="text-[10.5px] text-[#8c9aa9] truncate">
													{layaT(WALLET_XRAY_I18N.liquidTon)}
												</span>
												<span
													class="text-[13px] font-bold text-white tabular-nums inline-flex items-center gap-1"
													dir="ltr"
												>
													<TonIcon size={11} color="#38bdf8" />
													{formatEnNumber(w().summary.liquid_ton, 2)}
												</span>
												<span class="text-[10px] text-[#8c9aa9] font-mono" dir="ltr">
													${formatEnUsd(w().summary.liquid_ton_usd, 0)}
												</span>
											</div>

											<div class="bg-[#242e38] rounded-[7px] px-2.5 py-2 flex flex-col gap-0.5">
												<span class="text-[10.5px] text-[#8c9aa9] truncate">
													{layaT(WALLET_XRAY_I18N.stakedTon)}
												</span>
												<span
													class="text-[13px] font-bold text-white tabular-nums inline-flex items-center gap-1"
													dir="ltr"
												>
													<TonIcon size={11} color="#34d399" />
													{formatEnNumber(w().summary.staked_ton, 1)}
												</span>
												<span class="text-[10px] text-[#8c9aa9] font-mono" dir="ltr">
													${formatEnUsd(w().summary.staked_ton_usd, 0)}
												</span>
											</div>

											<div class="bg-[#242e38] rounded-[7px] px-2.5 py-2 flex flex-col gap-0.5">
												<span class="text-[10.5px] text-[#8c9aa9] truncate">
													{layaT(WALLET_XRAY_I18N.jettons)}
												</span>
												<span class="text-[13px] font-bold text-white tabular-nums" dir="ltr">
													${formatEnUsd(w().summary.jettons_usd, 0)}
												</span>
												<span class="text-[10px] text-[#a78bfa] font-mono" dir="ltr">
													{w().tokens.length} tokens
												</span>
											</div>

											<button
												type="button"
												onClick={() => setActiveTab('usernames')}
												class="bg-[#242e38] hover:bg-[#2d3945] rounded-[7px] px-2.5 py-2 flex flex-col gap-0.5 text-start transition-colors cursor-pointer"
											>
												<span class="text-[10.5px] text-[#8c9aa9] truncate">
													{layaT(WALLET_XRAY_I18N.tabUsernames)}
												</span>
												<span
													class="text-[13px] font-bold text-white tabular-nums inline-flex items-center gap-1"
													dir="ltr"
												>
													<TonIcon size={11} color="#4db2ff" />
													{formatEnNumber(w().summary.usernames_ton, 0)}
												</span>
												<span class="text-[10px] text-[#4db2ff] font-mono" dir="ltr">
													{w().summary.usernames_count}x ({w().telegram_identity.registered_count}{' '}
													TG)
												</span>
											</button>

											<button
												type="button"
												onClick={() => setActiveTab('numbers')}
												class="bg-[#242e38] hover:bg-[#2d3945] rounded-[7px] px-2.5 py-2 flex flex-col gap-0.5 text-start transition-colors cursor-pointer"
											>
												<span class="text-[10.5px] text-[#8c9aa9] truncate">
													{layaT(WALLET_XRAY_I18N.tabNumbers)}
												</span>
												<span
													class="text-[13px] font-bold text-white tabular-nums inline-flex items-center gap-1"
													dir="ltr"
												>
													<TonIcon size={11} color="#5aec8c" />
													{formatEnNumber(w().summary.numbers_ton, 0)}
												</span>
												<span class="text-[10px] text-[#5aec8c] font-mono" dir="ltr">
													{w().summary.numbers_count}x
												</span>
											</button>

											<button
												type="button"
												onClick={() => setActiveTab('gifts')}
												class="bg-[#242e38] hover:bg-[#2d3945] rounded-[7px] px-2.5 py-2 flex flex-col gap-0.5 text-start transition-colors cursor-pointer"
											>
												<span class="text-[10.5px] text-[#8c9aa9] truncate">
													{layaT(WALLET_XRAY_I18N.tabGifts)}
												</span>
												<span
													class="text-[13px] font-bold text-white tabular-nums inline-flex items-center gap-1"
													dir="ltr"
												>
													<TonIcon size={11} color="#ff9953" />
													{formatEnNumber(w().summary.gifts_ton, 0)}
												</span>
												<span class="text-[10px] text-[#ff9953] font-mono" dir="ltr">
													{w().summary.gifts_count}x
												</span>
											</button>
										</div>
									</div>
								</div>

								{/* 2. NAVIGATION TABS */}
								<div class="flex items-center gap-1.5 overflow-x-auto pb-1 no-scrollbar">
									{(
										[
											{
												id: 'overview' as WalletTab,
												icon: 'dashboard',
												label: layaT(WALLET_XRAY_I18N.tabOverview),
												count: null,
											},
											{
												id: 'usernames' as WalletTab,
												icon: 'alternate_email',
												label: layaT(WALLET_XRAY_I18N.tabUsernames),
												count: w().summary.usernames_count,
											},
											{
												id: 'numbers' as WalletTab,
												icon: 'dialpad',
												label: layaT(WALLET_XRAY_I18N.tabNumbers),
												count: w().summary.numbers_count,
											},
											{
												id: 'gifts' as WalletTab,
												icon: 'redeem',
												label: layaT(WALLET_XRAY_I18N.tabGifts),
												count: w().summary.gifts_count,
											},
											{
												id: 'assets' as WalletTab,
												icon: 'token',
												label: layaT(WALLET_XRAY_I18N.tabAssets),
												count: w().tokens.length + w().ton_domains.length + w().other_nfts.length,
											},
											{
												id: 'timeline' as WalletTab,
												icon: 'history',
												label: layaT(WALLET_XRAY_I18N.tabTimeline),
												count: w().timeline.length,
											},
										] as const
									).map((tab) => (
										<button
											type="button"
											onClick={() => {
												try {
													haptic.selection();
												} catch {}
												setActiveTab(tab.id);
											}}
											class={`h-9 px-3 rounded-[8px] text-[12px] font-semibold inline-flex items-center gap-1.5 shrink-0 transition-colors cursor-pointer ${
												activeTab() === tab.id
													? 'bg-[#4db2ff] text-[#0c141c]'
													: 'bg-[#1a2026] text-[#c7d0d9] hover:bg-[#242e38] border border-white/[0.06]'
											}`}
										>
											<span class="material-symbols-outlined text-[15px]">{tab.icon}</span>
											<span>{tab.label}</span>
											<Show when={tab.count !== null}>
												<span
													class={`px-1.5 py-0.2 rounded-full text-[10.5px] font-mono ${
														activeTab() === tab.id
															? 'bg-black/20 text-[#0c141c]'
															: 'bg-white/10 text-[#8c9aa9]'
													}`}
												>
													{tab.count}
												</span>
											</Show>
										</button>
									))}
								</div>

								{/* ── TAB 1: OVERVIEW & TELEGRAM ECONOMY ─────────────────────────────── */}
								<Show when={activeTab() === 'overview'}>
									<div class="flex flex-col gap-3.5">
										{/* A. REGISTERED ON TELEGRAM CARD */}
										<div class="frag-card p-4 flex flex-col gap-3">
											<div class="flex flex-wrap items-center justify-between gap-2">
												<div>
													<h2 class="text-[14.5px] font-bold text-white flex items-center gap-1.5">
														<span class="material-symbols-outlined text-[18px] text-[#5aec8c]">
															verified_user
														</span>
														<span>{layaT(WALLET_XRAY_I18N.registeredTitle)}</span>
													</h2>
													<p class="text-[11.5px] text-[#8c9aa9] mt-0.5">
														{layaT(WALLET_XRAY_I18N.registeredSubtitle)}
													</p>
												</div>
												<div class="flex items-center gap-2 text-[11px] font-mono">
													<span class="px-2 py-1 rounded-[6px] bg-[#5aec8c]/15 text-[#5aec8c] font-semibold">
														{w().telegram_identity.registered_count}{' '}
														{layaT(WALLET_XRAY_I18N.registeredCount)}
													</span>
													<span class="px-2 py-1 rounded-[6px] bg-white/8 text-[#8c9aa9]">
														{w().telegram_identity.idle_usernames_count}{' '}
														{layaT(WALLET_XRAY_I18N.idleCount)}
													</span>
												</div>
											</div>

											{/* Primary Reverse-DNS & Audience Reach Strip */}
											<Show
												when={
													w().telegram_identity.backresolve_domains.length > 0 ||
													w().telegram_identity.total_audience_reach > 0
												}
											>
												<div class="grid grid-cols-1 sm:grid-cols-2 gap-2">
													<Show when={w().telegram_identity.backresolve_domains.length > 0}>
														<div class="bg-[#1a2026] rounded-[8px] px-3 py-2 flex flex-col gap-1">
															<span class="text-[10.5px] text-[#8c9aa9]">
																{layaT(WALLET_XRAY_I18N.primaryDns)}
															</span>
															<div class="flex flex-wrap gap-1.5" dir="ltr">
																<For each={w().telegram_identity.backresolve_domains}>
																	{(dom) => (
																		<span class="px-2 py-0.5 rounded-[5px] bg-[#4db2ff]/15 text-[#4db2ff] text-[11.5px] font-mono font-semibold">
																			{dom}
																		</span>
																	)}
																</For>
															</div>
														</div>
													</Show>

													<Show when={w().telegram_identity.total_audience_reach > 0}>
														<div class="bg-[#1a2026] rounded-[8px] px-3 py-2 flex flex-col gap-0.5">
															<span class="text-[10.5px] text-[#8c9aa9]">
																{layaT(WALLET_XRAY_I18N.audienceReach)}
															</span>
															<span
																class="text-[15px] font-bold text-[#5aec8c] font-mono"
																dir="ltr"
															>
																{formatEnNumber(w().telegram_identity.total_audience_reach, 0)}{' '}
																subs/members
															</span>
														</div>
													</Show>
												</div>
											</Show>

											{/* Active Registered Telegram Accounts Grid */}
											<Show
												when={w().telegram_identity.registered_accounts.length > 0}
												fallback={
													<p class="text-[12px] text-[#8c9aa9] bg-[#1a2026] rounded-[8px] px-3 py-2.5">
														{layaT(WALLET_XRAY_I18N.noRegisteredYet)}
													</p>
												}
											>
												<div class="grid grid-cols-1 sm:grid-cols-2 gap-2">
													<For each={w().telegram_identity.registered_accounts}>
														{(acc) => (
															<div class="bg-[#1a2026] hover:bg-[#202830] rounded-[9px] p-2.5 border border-white/[0.05] flex items-center justify-between gap-2.5 transition-colors">
																<div class="flex items-center gap-2.5 min-w-0">
																	<Show
																		when={acc.avatar_url}
																		fallback={
																			<div class="w-9 h-9 rounded-full bg-[#242e38] flex items-center justify-center text-[#4db2ff] text-[13px] font-bold shrink-0">
																				@
																			</div>
																		}
																	>
																		<img
																			src={acc.avatar_url}
																			alt={acc.username}
																			class="w-9 h-9 rounded-full object-cover shrink-0 border border-white/10"
																		/>
																	</Show>
																	<div class="min-w-0">
																		<div class="flex items-center gap-1 min-w-0">
																			<span class="text-[13px] font-semibold text-white truncate">
																				{acc.display_title || `@${acc.username}`}
																			</span>
																			<Show when={acc.is_verified}>
																				<span class="material-symbols-outlined text-[14px] text-[#4db2ff] shrink-0">
																					verified
																				</span>
																			</Show>
																		</div>
																		<div
																			class="flex items-center gap-1.5 mt-0.5 text-[11px]"
																			dir="ltr"
																		>
																			<span class="font-mono text-[#4db2ff]">@{acc.username}</span>
																			<span
																				class="px-1.5 py-0.2 rounded text-[10px] font-semibold"
																				style={{
																					color: entityTypeColor(acc.entity_type),
																					'background-color': `${entityTypeColor(acc.entity_type)}18`,
																				}}
																			>
																				{entityTypeLabel(acc.entity_type)}
																			</span>
																			<Show when={(acc.members_count || 0) > 0}>
																				<span class="text-[#8c9aa9] font-mono">
																					{formatEnNumber(acc.members_count, 0)}
																				</span>
																			</Show>
																		</div>
																	</div>
																</div>
																<a
																	href={acc.telegram_url}
																	target="_blank"
																	rel="noreferrer"
																	class="px-2.5 h-7 rounded-[6px] bg-[#242e38] hover:bg-[#2f3c49] text-[#4db2ff] text-[11px] font-semibold inline-flex items-center gap-0.5 shrink-0"
																>
																	<span>t.me</span>
																	<span class="material-symbols-outlined text-[12px]">
																		north_east
																	</span>
																</a>
															</div>
														)}
													</For>
												</div>
											</Show>

											{/* Quick +888 Telegram Registration Check Links */}
											<Show when={w().numbers.length > 0}>
												<div class="pt-1 flex flex-col gap-1.5">
													<span class="text-[11px] text-[#8c9aa9]">
														{layaT(WALLET_XRAY_I18N.numbersRegHint)}
													</span>
													<div class="flex flex-wrap gap-1.5" dir="ltr">
														<For each={w().numbers.slice(0, 8)}>
															{(num) => (
																<a
																	href={num.telegram_url}
																	target="_blank"
																	rel="noreferrer"
																	class="px-2.5 py-1 rounded-[6px] bg-[#242e38] hover:bg-[#2e3a47] text-[11.5px] font-mono text-[#5aec8c] inline-flex items-center gap-1"
																>
																	<span>{num.display_number}</span>
																	<span class="material-symbols-outlined text-[12px]">
																		north_east
																	</span>
																</a>
															)}
														</For>
													</div>
												</div>
											</Show>
										</div>

										{/* B. TELEGRAM & FRAGMENT ON-CHAIN ECONOMY (4 KPI CARDS) */}
										<div class="frag-card p-4 flex flex-col gap-3">
											<div>
												<h2 class="text-[14.5px] font-bold text-white flex items-center gap-1.5">
													<span class="material-symbols-outlined text-[18px] text-[#ff9953]">
														analytics
													</span>
													<span>{layaT(WALLET_XRAY_I18N.economyTitle)}</span>
												</h2>
												<p class="text-[11px] text-[#8c9aa9] mt-0.5">
													{layaT(WALLET_XRAY_I18N.economyScopeNote).replace(
														'{events}',
														formatEnNumber(w().activity.events_scanned, 0),
													)}
												</p>
											</div>

											<div class="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
												{/* 1. Telegram Stars */}
												<div class="bg-[#1a2026] rounded-[10px] p-3.5 border border-[#facc15]/15 flex flex-col gap-2">
													<div class="flex items-center justify-between gap-2">
														<span class="text-[12px] font-semibold text-[#facc15] inline-flex items-center gap-1.5">
															<span class="material-symbols-outlined text-[17px]">star</span>
															{layaT(WALLET_XRAY_I18N.starsTitle)}
														</span>
														<Show when={w().telegram_economy.stars.history.length > 0}>
															<button
																type="button"
																onClick={() =>
																	setOpenEconLog(openEconLog() === 'stars' ? null : 'stars')
																}
																class="text-[11px] text-[#4db2ff] hover:underline cursor-pointer"
															>
																{layaT(WALLET_XRAY_I18N.showReceipts)} (
																{w().telegram_economy.stars.history.length})
															</button>
														</Show>
													</div>
													<div class="flex items-baseline justify-between gap-2">
														<span class="text-[20px] font-bold text-white font-mono" dir="ltr">
															⭐ {formatEnNumber(w().telegram_economy.stars.total_stars, 0)}
														</span>
														<span class="text-[12px] font-mono text-[#c7d0d9]" dir="ltr">
															{formatEnNumber(w().telegram_economy.stars.total_ton, 2)} TON ($
															{formatEnUsd(w().telegram_economy.stars.total_usd, 0)})
														</span>
													</div>
													<div class="flex items-center justify-between text-[11px] text-[#8c9aa9]">
														<span>
															{w().telegram_economy.stars.purchase_count}{' '}
															{layaT(WALLET_XRAY_I18N.purchasesLabel)}
														</span>
														<Show when={w().telegram_economy.stars.last_purchase_at}>
															<span>
																{formatShortDate(w().telegram_economy.stars.last_purchase_at)}
															</span>
														</Show>
													</div>
													<Show when={openEconLog() === 'stars'}>
														<div class="mt-1 pt-2 border-t border-white/[0.07] flex flex-col gap-1.5 max-h-48 overflow-y-auto">
															<For each={w().telegram_economy.stars.history}>
																{(h) => (
																	<a
																		href={`https://tonviewer.com/transaction/${h.event_id}`}
																		target="_blank"
																		rel="noreferrer"
																		class="flex items-center justify-between text-[11px] bg-[#242e38] rounded px-2 py-1 hover:bg-[#2c3845]"
																		dir="ltr"
																	>
																		<span class="text-[#facc15] font-mono font-semibold">
																			⭐ {formatEnNumber(h.stars, 0)}
																		</span>
																		<span class="text-white font-mono">
																			{formatEnNumber(h.amount_ton, 2)} TON
																		</span>
																		<span class="text-[#8c9aa9]">
																			{formatShortDate(h.timestamp)}
																		</span>
																	</a>
																)}
															</For>
														</div>
													</Show>
												</div>

												{/* 2. Telegram Premium */}
												<div class="bg-[#1a2026] rounded-[10px] p-3.5 border border-[#c084fc]/15 flex flex-col gap-2">
													<div class="flex items-center justify-between gap-2">
														<span class="text-[12px] font-semibold text-[#c084fc] inline-flex items-center gap-1.5">
															<span class="material-symbols-outlined text-[17px]">
																workspace_premium
															</span>
															{layaT(WALLET_XRAY_I18N.premiumTitle)}
														</span>
														<Show when={w().telegram_economy.premium.history.length > 0}>
															<button
																type="button"
																onClick={() =>
																	setOpenEconLog(openEconLog() === 'premium' ? null : 'premium')
																}
																class="text-[11px] text-[#4db2ff] hover:underline cursor-pointer"
															>
																{layaT(WALLET_XRAY_I18N.showReceipts)} (
																{w().telegram_economy.premium.history.length})
															</button>
														</Show>
													</div>
													<div class="flex items-baseline justify-between gap-2">
														<span class="text-[20px] font-bold text-white font-mono" dir="ltr">
															{w().telegram_economy.premium.purchase_count}x{' '}
															<span class="text-[13px] text-[#c084fc]">
																({w().telegram_economy.premium.total_months}{' '}
																{layaT(WALLET_XRAY_I18N.monthsLabel)})
															</span>
														</span>
														<span class="text-[12px] font-mono text-[#c7d0d9]" dir="ltr">
															{formatEnNumber(w().telegram_economy.premium.total_ton, 2)} TON ($
															{formatEnUsd(w().telegram_economy.premium.total_usd, 0)})
														</span>
													</div>
													<div
														class="flex items-center gap-1.5 text-[10.5px] font-mono text-[#8c9aa9]"
														dir="ltr"
													>
														<span class="px-1.5 py-0.5 rounded bg-white/5">
															3m: {w().telegram_economy.premium.count_3m}
														</span>
														<span class="px-1.5 py-0.5 rounded bg-white/5">
															6m: {w().telegram_economy.premium.count_6m}
														</span>
														<span class="px-1.5 py-0.5 rounded bg-white/5">
															1y: {w().telegram_economy.premium.count_12m}
														</span>
													</div>
													<Show when={openEconLog() === 'premium'}>
														<div class="mt-1 pt-2 border-t border-white/[0.07] flex flex-col gap-1.5 max-h-48 overflow-y-auto">
															<For each={w().telegram_economy.premium.history}>
																{(h) => (
																	<a
																		href={`https://tonviewer.com/transaction/${h.event_id}`}
																		target="_blank"
																		rel="noreferrer"
																		class="flex items-center justify-between text-[11px] bg-[#242e38] rounded px-2 py-1 hover:bg-[#2c3845]"
																		dir="ltr"
																	>
																		<span class="text-[#c084fc] font-mono font-semibold">
																			Premium {h.plan_label}
																		</span>
																		<span class="text-white font-mono">
																			{formatEnNumber(h.amount_ton, 2)} TON
																		</span>
																		<span class="text-[#8c9aa9]">
																			{formatShortDate(h.timestamp)}
																		</span>
																	</a>
																)}
															</For>
														</div>
													</Show>
												</div>

												{/* 3. Telegram Ads */}
												<div class="bg-[#1a2026] rounded-[10px] p-3.5 border border-[#38bdf8]/15 flex flex-col gap-2">
													<div class="flex items-center justify-between gap-2">
														<span class="text-[12px] font-semibold text-[#38bdf8] inline-flex items-center gap-1.5">
															<span class="material-symbols-outlined text-[17px]">campaign</span>
															{layaT(WALLET_XRAY_I18N.adsTitle)}
														</span>
														<Show when={w().telegram_economy.ads.history.length > 0}>
															<button
																type="button"
																onClick={() =>
																	setOpenEconLog(openEconLog() === 'ads' ? null : 'ads')
																}
																class="text-[11px] text-[#4db2ff] hover:underline cursor-pointer"
															>
																{layaT(WALLET_XRAY_I18N.showReceipts)} (
																{w().telegram_economy.ads.history.length})
															</button>
														</Show>
													</div>
													<div class="flex items-baseline justify-between gap-2">
														<span class="text-[20px] font-bold text-white font-mono" dir="ltr">
															{formatEnNumber(w().telegram_economy.ads.total_ton, 2)} TON
														</span>
														<span class="text-[12px] font-mono text-[#38bdf8]" dir="ltr">
															${formatEnUsd(w().telegram_economy.ads.total_usd, 0)}
														</span>
													</div>
													<div class="flex items-center justify-between text-[11px] text-[#8c9aa9]">
														<span>
															{w().telegram_economy.ads.topup_count}{' '}
															{layaT(WALLET_XRAY_I18N.topupsLabel)}
														</span>
														<Show when={w().telegram_economy.ads.largest_topup_ton > 0}>
															<span dir="ltr">
																{layaT(WALLET_XRAY_I18N.largestTopup)}:{' '}
																{formatEnNumber(w().telegram_economy.ads.largest_topup_ton, 1)} TON
															</span>
														</Show>
													</div>
													<Show when={openEconLog() === 'ads'}>
														<div class="mt-1 pt-2 border-t border-white/[0.07] flex flex-col gap-1.5 max-h-48 overflow-y-auto">
															<For each={w().telegram_economy.ads.history}>
																{(h) => (
																	<a
																		href={`https://tonviewer.com/transaction/${h.event_id}`}
																		target="_blank"
																		rel="noreferrer"
																		class="flex items-center justify-between text-[11px] bg-[#242e38] rounded px-2 py-1 hover:bg-[#2c3845]"
																		dir="ltr"
																	>
																		<span class="text-[#38bdf8] font-mono font-semibold">
																			{formatEnNumber(h.amount_ton, 2)} TON
																		</span>
																		<span class="text-white font-mono">
																			${formatEnUsd(h.amount_usd, 0)}
																		</span>
																		<span class="text-[#8c9aa9]">
																			{formatShortDate(h.timestamp)}
																		</span>
																	</a>
																)}
															</For>
														</div>
													</Show>
												</div>

												{/* 4. Telegram Creator Revenue */}
												<div class="bg-[#1a2026] rounded-[10px] p-3.5 border border-[#5aec8c]/15 flex flex-col gap-2">
													<div class="flex items-center justify-between gap-2">
														<span class="text-[12px] font-semibold text-[#5aec8c] inline-flex items-center gap-1.5">
															<span class="material-symbols-outlined text-[17px]">
																monetization_on
															</span>
															{layaT(WALLET_XRAY_I18N.creatorTitle)}
														</span>
														<Show when={w().telegram_economy.creator_revenue.history.length > 0}>
															<button
																type="button"
																onClick={() =>
																	setOpenEconLog(openEconLog() === 'creator' ? null : 'creator')
																}
																class="text-[11px] text-[#4db2ff] hover:underline cursor-pointer"
															>
																{layaT(WALLET_XRAY_I18N.showReceipts)} (
																{w().telegram_economy.creator_revenue.history.length})
															</button>
														</Show>
													</div>
													<div class="flex items-baseline justify-between gap-2">
														<span class="text-[20px] font-bold text-[#5aec8c] font-mono" dir="ltr">
															+{formatEnNumber(w().telegram_economy.creator_revenue.total_ton, 2)}{' '}
															TON
														</span>
														<span class="text-[12px] font-mono text-[#c7d0d9]" dir="ltr">
															${formatEnUsd(w().telegram_economy.creator_revenue.total_usd, 0)}
														</span>
													</div>
													<div class="flex flex-wrap items-center gap-1.5 text-[10.5px] font-mono text-[#8c9aa9]">
														<span class="px-1.5 py-0.5 rounded bg-white/5">
															{layaT(WALLET_XRAY_I18N.channelRev)}:{' '}
															{formatEnNumber(w().telegram_economy.creator_revenue.channel_ton, 1)}
														</span>
														<span class="px-1.5 py-0.5 rounded bg-white/5">
															{layaT(WALLET_XRAY_I18N.botRev)}:{' '}
															{formatEnNumber(w().telegram_economy.creator_revenue.bot_ton, 1)}
														</span>
														<span class="px-1.5 py-0.5 rounded bg-white/5">
															{layaT(WALLET_XRAY_I18N.userRev)}:{' '}
															{formatEnNumber(
																w().telegram_economy.creator_revenue.user_reward_ton,
																1,
															)}
														</span>
													</div>
													<Show when={openEconLog() === 'creator'}>
														<div class="mt-1 pt-2 border-t border-white/[0.07] flex flex-col gap-1.5 max-h-48 overflow-y-auto">
															<For each={w().telegram_economy.creator_revenue.history}>
																{(h) => (
																	<a
																		href={`https://tonviewer.com/transaction/${h.event_id}`}
																		target="_blank"
																		rel="noreferrer"
																		class="flex items-center justify-between text-[11px] bg-[#242e38] rounded px-2 py-1 hover:bg-[#2c3845]"
																		dir="ltr"
																	>
																		<span class="text-[#5aec8c] uppercase font-mono font-semibold">
																			{h.source}
																		</span>
																		<span class="text-white font-mono">
																			+{formatEnNumber(h.amount_ton, 2)} TON
																		</span>
																		<span class="text-[#8c9aa9]">
																			{formatShortDate(h.timestamp)}
																		</span>
																	</a>
																)}
															</For>
														</div>
													</Show>
												</div>
											</div>
										</div>

										{/* C. FRAGMENT TRADING & CASHFLOW TELEMETRY */}
										<div class="frag-card p-4 flex flex-col gap-3">
											<h2 class="text-[14.5px] font-bold text-white flex items-center gap-1.5">
												<span class="material-symbols-outlined text-[18px] text-[#4db2ff]">
													gavel
												</span>
												<span>{layaT(WALLET_XRAY_I18N.fragmentTradingTitle)}</span>
											</h2>

											<div class="grid grid-cols-2 sm:grid-cols-4 gap-2">
												<div class="bg-[#1a2026] rounded-[8px] p-2.5">
													<span class="text-[10.5px] text-[#8c9aa9] block">
														{layaT(WALLET_XRAY_I18N.auctionSales)}
													</span>
													<span
														class="text-[14px] font-bold text-[#5aec8c] font-mono block mt-0.5"
														dir="ltr"
													>
														{formatEnNumber(
															w().telegram_economy.fragment_trading.auction_sales_ton,
															1,
														)}{' '}
														TON
													</span>
													<span class="text-[10px] text-[#8c9aa9] font-mono">
														{w().telegram_economy.fragment_trading.auction_sales_count}x
													</span>
												</div>

												<div class="bg-[#1a2026] rounded-[8px] p-2.5">
													<span class="text-[10.5px] text-[#8c9aa9] block">
														{layaT(WALLET_XRAY_I18N.auctionBids)}
													</span>
													<span
														class="text-[14px] font-bold text-[#ff9953] font-mono block mt-0.5"
														dir="ltr"
													>
														{formatEnNumber(
															w().telegram_economy.fragment_trading.auction_bids_ton,
															1,
														)}{' '}
														TON
													</span>
													<span class="text-[10px] text-[#8c9aa9] font-mono">
														{w().telegram_economy.fragment_trading.auction_bids_count}x
													</span>
												</div>

												<div class="bg-[#1a2026] rounded-[8px] p-2.5">
													<span class="text-[10.5px] text-[#8c9aa9] block">
														{layaT(WALLET_XRAY_I18N.tonInflow)}
													</span>
													<span
														class="text-[14px] font-bold text-white font-mono block mt-0.5"
														dir="ltr"
													>
														+{formatEnNumber(w().activity.ton_inflow, 1)} TON
													</span>
													<span class="text-[10px] text-[#8c9aa9] font-mono">
														{layaT(WALLET_XRAY_I18N.activeDays)}: {w().activity.active_days}
													</span>
												</div>

												<div class="bg-[#1a2026] rounded-[8px] p-2.5">
													<span class="text-[10.5px] text-[#8c9aa9] block">
														{layaT(WALLET_XRAY_I18N.tonOutflow)}
													</span>
													<span
														class="text-[14px] font-bold text-white font-mono block mt-0.5"
														dir="ltr"
													>
														-{formatEnNumber(w().activity.ton_outflow, 1)} TON
													</span>
													<span class="text-[10px] text-[#8c9aa9] font-mono">
														{layaT(WALLET_XRAY_I18N.dexSwaps)}: {w().activity.swaps_count}
													</span>
												</div>
											</div>

											{/* Previously Sold Fragment Assets */}
											<Show when={w().telegram_economy.fragment_trading.sold_assets.length > 0}>
												<div class="flex flex-col gap-1.5">
													<span class="text-[11.5px] font-semibold text-[#8c9aa9]">
														{layaT(WALLET_XRAY_I18N.soldAssetsLabel)}
													</span>
													<div class="flex flex-wrap gap-1.5" dir="ltr">
														<For each={w().telegram_economy.fragment_trading.sold_assets}>
															{(sa) => (
																<a
																	href={`https://tonviewer.com/transaction/${sa.event_id}`}
																	target="_blank"
																	rel="noreferrer"
																	class="px-2.5 py-1 rounded-[6px] bg-[#5aec8c]/10 border border-[#5aec8c]/20 text-[11.5px] font-mono inline-flex items-center gap-1.5 hover:bg-[#5aec8c]/20"
																>
																	<span class="text-white font-semibold">{sa.asset}</span>
																	<span class="text-[#5aec8c]">
																		+{formatEnNumber(sa.amount_ton, 1)} TON
																	</span>
																</a>
															)}
														</For>
													</div>
												</div>
											</Show>
										</div>

										{/* D. ON-CHAIN SECURITY SHIELD */}
										<Show when={w().security}>
											{(sec) => (
												<div
													class="frag-card p-4 border-s-[3px] flex flex-col gap-2.5"
													style={{ 'border-inline-start-color': secColor() }}
												>
													<div class="flex items-center justify-between gap-2">
														<span class="text-[13.5px] font-bold text-white inline-flex items-center gap-1.5">
															<span
																class="material-symbols-outlined text-[18px]"
																style={{ color: secColor() }}
															>
																{secLevel() === 'critical'
																	? 'gpp_bad'
																	: secLevel() === 'caution'
																		? 'gpp_maybe'
																		: 'verified_user'}
															</span>
															{layaT(WALLET_SHIELD_I18N.title)}
														</span>
														<span
															class="px-2 py-0.5 rounded-[5px] text-[11px] font-semibold"
															style={{
																color: secColor(),
																'background-color': `${secColor()}1a`,
															}}
														>
															{secLevel() === 'critical'
																? layaT(WALLET_SHIELD_I18N.statusCritical)
																: secLevel() === 'caution'
																	? layaT(WALLET_SHIELD_I18N.statusCaution)
																	: secLevel() === 'safe'
																		? layaT(WALLET_SHIELD_I18N.statusSafe)
																		: layaT(WALLET_SHIELD_I18N.statusUninit)}
														</span>
													</div>
													<p class="text-[12px] text-[#c7d0d9] leading-[1.45]">
														{sec().is_scam
															? layaT(WALLET_SHIELD_I18N.summaryCriticalScam)
															: sec().signature_allowed === false
																? layaT(WALLET_SHIELD_I18N.summaryCriticalLockout)
																: sec().has_extensions
																	? layaT(WALLET_SHIELD_I18N.summaryCautionExt).replace(
																			/\{count\}/g,
																			String(Math.max(1, sec().extensions_count)),
																		)
																	: layaT(WALLET_SHIELD_I18N.summarySafe)}
													</p>
													<Show when={w().spam_nfts_filtered > 0 || w().spam_tokens_hidden > 0}>
														<span class="text-[11px] text-[#8c9aa9]">
															🛡️{' '}
															{layaT(WALLET_XRAY_I18N.spamFilteredNote)
																.replace('{nfts}', String(w().spam_nfts_filtered))
																.replace('{tokens}', String(w().spam_tokens_hidden))}
														</span>
													</Show>
												</div>
											)}
										</Show>
									</div>
								</Show>

								{/* ── TAB 2: USERNAMES ───────────────────────────────────────────────── */}
								<Show when={activeTab() === 'usernames'}>
									<div class="frag-card p-4 flex flex-col gap-3">
										<div class="flex flex-col sm:flex-row gap-2">
											<input
												type="text"
												value={usernameSearch()}
												onInput={(e) => setUsernameSearch(e.currentTarget.value)}
												placeholder={layaT(WALLET_XRAY_I18N.searchUsernamesPlaceholder)}
												class="flex-1 bg-[#242e38] rounded-[8px] px-3 py-2 text-[12.5px] text-white placeholder:text-[#8c9aa9] focus:outline-none"
											/>
											<div class="flex items-center gap-1.5 overflow-x-auto no-scrollbar">
												{(
													[
														{
															id: 'all' as UsernameFilter,
															label: layaT(WALLET_XRAY_I18N.filterAll),
														},
														{
															id: 'registered' as UsernameFilter,
															label: layaT(WALLET_XRAY_I18N.filterRegistered),
														},
														{
															id: 'idle' as UsernameFilter,
															label: layaT(WALLET_XRAY_I18N.filterIdle),
														},
														{
															id: 'sale' as UsernameFilter,
															label: layaT(WALLET_XRAY_I18N.filterOnSale),
														},
														{
															id: '4char' as UsernameFilter,
															label: layaT(WALLET_XRAY_I18N.filter4Char),
														},
													] as const
												).map((f) => (
													<button
														type="button"
														onClick={() => setUsernameFilter(f.id)}
														class={`h-8 px-2.5 rounded-[7px] text-[11.5px] font-semibold shrink-0 cursor-pointer transition-colors ${
															usernameFilter() === f.id
																? 'bg-[#4db2ff] text-[#0c141c]'
																: 'bg-[#242e38] text-[#c7d0d9] hover:bg-[#2d3945]'
														}`}
													>
														{f.label}
													</button>
												))}
											</div>
										</div>

										<Show
											when={filteredUsernames().length > 0}
											fallback={
												<p class="text-[12.5px] text-[#8c9aa9] text-center py-6">
													{layaT(WALLET_XRAY_I18N.emptyTab)}
												</p>
											}
										>
											<div class="flex flex-col gap-2">
												<For each={filteredUsernames()}>
													{(u) => (
														<div class="bg-[#1a2026] hover:bg-[#202830] rounded-[9px] p-3 border border-white/[0.05] flex flex-wrap items-center justify-between gap-2.5 transition-colors">
															<div class="flex items-center gap-2.5 min-w-0">
																<Show
																	when={u.telegram_avatar}
																	fallback={
																		<div class="w-9 h-9 rounded-full bg-[#242e38] flex items-center justify-center text-[#4db2ff] font-bold text-[13px] shrink-0">
																			@
																		</div>
																	}
																>
																	<img
																		src={u.telegram_avatar}
																		alt={u.username}
																		class="w-9 h-9 rounded-full object-cover shrink-0"
																	/>
																</Show>
																<div class="min-w-0">
																	<div class="flex flex-wrap items-center gap-1.5" dir="ltr">
																		<span class="text-[14px] font-bold text-white font-mono">
																			@{u.username}
																		</span>
																		<Show when={u.is_primary_dns}>
																			<span class="px-1.5 py-0.2 rounded bg-[#4db2ff]/20 text-[#4db2ff] text-[10px] font-bold">
																				PRIMARY DNS
																			</span>
																		</Show>
																		<Show when={u.on_sale}>
																			<span class="px-1.5 py-0.2 rounded bg-[#ff9953]/20 text-[#ff9953] text-[10px] font-bold">
																				ON SALE · {formatEnNumber(u.sale_price_ton, 0)} TON
																			</span>
																		</Show>
																		<Show when={u.probed}>
																			<span
																				class="px-1.5 py-0.2 rounded text-[10px] font-semibold"
																				style={{
																					color: entityTypeColor(u.telegram_type),
																					'background-color': `${entityTypeColor(u.telegram_type)}18`,
																				}}
																			>
																				{entityTypeLabel(u.telegram_type)}
																				<Show when={(u.telegram_members || 0) > 0}>
																					{' '}
																					· {formatEnNumber(u.telegram_members, 0)}
																				</Show>
																			</span>
																		</Show>
																	</div>
																	<Show when={u.telegram_title}>
																		<div class="text-[11.5px] text-[#c7d0d9] mt-0.5 flex items-center gap-1 truncate">
																			<span>{u.telegram_title}</span>
																			<Show when={u.telegram_verified}>
																				<span class="material-symbols-outlined text-[13px] text-[#4db2ff]">
																					verified
																				</span>
																			</Show>
																		</div>
																	</Show>
																</div>
															</div>

															<div class="flex items-center gap-2.5 ms-auto">
																<div class="text-end" dir="ltr">
																	<div class="text-[13.5px] font-bold text-white font-mono inline-flex items-center gap-1">
																		<TonIcon size={11} color="#4db2ff" />
																		{formatEnNumber(u.estimated_ton, 0)}
																	</div>
																	<div class="text-[10.5px] text-[#8c9aa9] font-mono">
																		${formatEnUsd(u.estimated_usd, 0)}
																	</div>
																</div>
																<button
																	type="button"
																	onClick={() =>
																		navigate(`/username?u=${encodeURIComponent(u.username)}`)
																	}
																	class="px-2.5 h-7 rounded-[6px] bg-[#242e38] hover:bg-[#4db2ff] hover:text-[#0c141c] text-[11px] font-semibold text-[#4db2ff] transition-colors cursor-pointer"
																>
																	{layaT(WALLET_XRAY_I18N.analyzeBtn)}
																</button>
																<a
																	href={u.telegram_url}
																	target="_blank"
																	rel="noreferrer"
																	class="px-2 h-7 rounded-[6px] bg-[#242e38] hover:bg-[#2f3c49] text-[#c7d0d9] text-[11px] inline-flex items-center"
																>
																	<span class="material-symbols-outlined text-[14px]">
																		north_east
																	</span>
																</a>
															</div>
														</div>
													)}
												</For>
											</div>
										</Show>
									</div>
								</Show>

								{/* ── TAB 3: +888 ANONYMOUS NUMBERS ──────────────────────────────────── */}
								<Show when={activeTab() === 'numbers'}>
									<div class="frag-card p-4 flex flex-col gap-3">
										<div class="flex items-center gap-1.5 overflow-x-auto no-scrollbar">
											{(
												[
													{ id: 'all' as NumberFilter, label: layaT(WALLET_XRAY_I18N.filterAll) },
													{
														id: 'genesis' as NumberFilter,
														label: layaT(WALLET_XRAY_I18N.filterGenesis),
													},
													{ id: 'elite' as NumberFilter, label: 'Grail / Apex' },
													{
														id: 'sale' as NumberFilter,
														label: layaT(WALLET_XRAY_I18N.filterOnSale),
													},
												] as const
											).map((f) => (
												<button
													type="button"
													onClick={() => setNumberFilter(f.id)}
													class={`h-8 px-2.5 rounded-[7px] text-[11.5px] font-semibold shrink-0 cursor-pointer transition-colors ${
														numberFilter() === f.id
															? 'bg-[#5aec8c] text-[#0c141c]'
															: 'bg-[#242e38] text-[#c7d0d9] hover:bg-[#2d3945]'
													}`}
												>
													{f.label}
												</button>
											))}
										</div>

										<Show
											when={filteredNumbers().length > 0}
											fallback={
												<p class="text-[12.5px] text-[#8c9aa9] text-center py-6">
													{layaT(WALLET_XRAY_I18N.emptyTab)}
												</p>
											}
										>
											<div class="flex flex-col gap-2">
												<For each={filteredNumbers()}>
													{(n) => (
														<div class="bg-[#1a2026] hover:bg-[#202830] rounded-[9px] p-3 border border-white/[0.05] flex flex-wrap items-center justify-between gap-2.5 transition-colors">
															<div class="min-w-0">
																<div class="flex flex-wrap items-center gap-1.5" dir="ltr">
																	<span class="text-[15px] font-bold text-white font-mono">
																		{n.display_number}
																	</span>
																	<span
																		class={`px-1.5 py-0.2 rounded text-[10px] font-bold ${
																			n.is_genesis
																				? 'bg-[#ff9953]/20 text-[#ffb366]'
																				: 'bg-[#5aec8c]/15 text-[#5aec8c]'
																		}`}
																	>
																		{n.tier}
																	</span>
																	<Show when={n.on_sale}>
																		<span class="px-1.5 py-0.2 rounded bg-[#ff9953]/20 text-[#ff9953] text-[10px] font-bold">
																			ON SALE · {formatEnNumber(n.sale_price_ton, 0)} TON
																		</span>
																	</Show>
																</div>
																<div
																	class="text-[11px] text-[#8c9aa9] mt-0.5 flex flex-wrap items-center gap-2"
																	dir="ltr"
																>
																	<span>{n.club}</span>
																	<span>•</span>
																	<span>Rarity {n.rarity_score}/100</span>
																	<Show when={n.global_rank > 0}>
																		<span>•</span>
																		<span>Rank #{formatEnNumber(n.global_rank, 0)}</span>
																	</Show>
																</div>
															</div>

															<div class="flex items-center gap-2 ms-auto">
																<div class="text-end" dir="ltr">
																	<div class="text-[13.5px] font-bold text-white font-mono inline-flex items-center gap-1">
																		<TonIcon size={11} color="#5aec8c" />
																		{formatEnNumber(n.estimated_ton, 0)}
																	</div>
																	<div class="text-[10.5px] text-[#8c9aa9] font-mono">
																		${formatEnUsd(n.estimated_usd, 0)}
																	</div>
																</div>
																<button
																	type="button"
																	onClick={() =>
																		navigate(
																			`/numbers/report?n=${encodeURIComponent(n.number.replace(/[^\d]/g, ''))}`,
																		)
																	}
																	class="px-2.5 h-7 rounded-[6px] bg-[#242e38] hover:bg-[#5aec8c] hover:text-[#0c141c] text-[11px] font-semibold text-[#5aec8c] transition-colors cursor-pointer"
																>
																	{layaT(WALLET_XRAY_I18N.analyzeBtn)}
																</button>
																<a
																	href={n.telegram_url}
																	target="_blank"
																	rel="noreferrer"
																	class="px-2 h-7 rounded-[6px] bg-[#242e38] hover:bg-[#2f3c49] text-[#c7d0d9] text-[11px] inline-flex items-center"
																>
																	{layaT(WALLET_XRAY_I18N.openTgBtn)}
																</a>
															</div>
														</div>
													)}
												</For>
											</div>
										</Show>
									</div>
								</Show>

								{/* ── TAB 4: ON-CHAIN TELEGRAM COLLECTIBLE GIFTS ─────────────────────── */}
								<Show when={activeTab() === 'gifts'}>
									<div class="frag-card p-4 flex flex-col gap-3">
										<div class="flex items-center gap-1.5 overflow-x-auto no-scrollbar">
											{(
												[
													{ id: 'all' as GiftFilter, label: layaT(WALLET_XRAY_I18N.filterAll) },
													{
														id: 'black' as GiftFilter,
														label: layaT(WALLET_XRAY_I18N.filterBlackBg),
													},
													{
														id: 'elite' as GiftFilter,
														label: layaT(WALLET_XRAY_I18N.filterEliteSerial),
													},
													{
														id: 'sale' as GiftFilter,
														label: layaT(WALLET_XRAY_I18N.filterOnSale),
													},
												] as const
											).map((f) => (
												<button
													type="button"
													onClick={() => setGiftFilter(f.id)}
													class={`h-8 px-2.5 rounded-[7px] text-[11.5px] font-semibold shrink-0 cursor-pointer transition-colors ${
														giftFilter() === f.id
															? 'bg-[#ff9953] text-[#0c141c]'
															: 'bg-[#242e38] text-[#c7d0d9] hover:bg-[#2d3945]'
													}`}
												>
													{f.label}
												</button>
											))}
										</div>

										<Show
											when={filteredGifts().length > 0}
											fallback={
												<p class="text-[12.5px] text-[#8c9aa9] text-center py-6">
													{layaT(WALLET_XRAY_I18N.emptyTab)}
												</p>
											}
										>
											<div class="grid grid-cols-2 sm:grid-cols-3 gap-2.5">
												<For each={filteredGifts()}>
													{(g) => (
														<div class="bg-[#1a2026] hover:bg-[#202830] rounded-[10px] overflow-hidden border border-white/[0.06] flex flex-col transition-colors">
															<div class="relative aspect-square bg-[#12171d] overflow-hidden">
																<Show
																	when={g.image_url}
																	fallback={
																		<div class="w-full h-full flex items-center justify-center text-[#ff9953]">
																			<span class="material-symbols-outlined text-[36px]">
																				redeem
																			</span>
																		</div>
																	}
																>
																	<img
																		src={g.image_url}
																		alt={g.name}
																		loading="lazy"
																		class="w-full h-full object-cover"
																	/>
																</Show>
																<div class="absolute top-1.5 start-1.5 flex flex-wrap gap-1">
																	<Show when={g.is_black_backdrop}>
																		<span class="px-1.5 py-0.5 rounded bg-black/80 text-white text-[9.5px] font-bold border border-white/20">
																			ONYX BLACK
																		</span>
																	</Show>
																	<Show when={g.is_elite_serial}>
																		<span class="px-1.5 py-0.5 rounded bg-[#ff9953]/90 text-[#0c141c] text-[9.5px] font-bold">
																			ELITE #{g.serial_number}
																		</span>
																	</Show>
																</div>
																<Show when={g.on_sale}>
																	<span class="absolute bottom-1.5 end-1.5 px-1.5 py-0.5 rounded bg-[#5aec8c]/90 text-[#0c141c] text-[10px] font-bold font-mono">
																		{formatEnNumber(g.sale_price_ton, 0)} TON
																	</span>
																</Show>
															</div>

															<div class="p-2.5 flex flex-col gap-1.5 flex-1">
																<div class="text-[12.5px] font-bold text-white truncate" dir="ltr">
																	{g.name}
																</div>
																<div class="flex flex-wrap gap-1 text-[10px] text-[#c7d0d9]">
																	<Show when={g.model_trait}>
																		<span class="px-1.5 py-0.5 rounded bg-white/6 truncate max-w-full">
																			{g.model_trait}
																		</span>
																	</Show>
																	<Show when={g.backdrop_trait}>
																		<span class="px-1.5 py-0.5 rounded bg-white/6 truncate max-w-full">
																			{g.backdrop_trait}
																		</span>
																	</Show>
																</div>

																<div class="mt-auto pt-1.5 border-t border-white/[0.06] flex items-center justify-between gap-1">
																	<span
																		class="text-[12px] font-bold text-[#ff9953] font-mono inline-flex items-center gap-0.5"
																		dir="ltr"
																	>
																		<TonIcon size={10} color="#ff9953" />
																		{formatEnNumber(g.estimated_ton, 1)}
																	</span>
																	<div class="flex items-center gap-1">
																		<button
																			type="button"
																			onClick={() =>
																				navigate(`/gifts/report?g=${encodeURIComponent(g.slug)}`)
																			}
																			class="px-2 py-0.5 rounded bg-[#242e38] hover:bg-[#ff9953] hover:text-[#0c141c] text-[10.5px] font-semibold text-[#ff9953] cursor-pointer"
																		>
																			{layaT(WALLET_XRAY_I18N.analyzeBtn)}
																		</button>
																		<a
																			href={g.telegram_nft_url}
																			target="_blank"
																			rel="noreferrer"
																			class="p-0.5 rounded bg-[#242e38] text-[#8c9aa9] hover:text-white inline-flex"
																		>
																			<span class="material-symbols-outlined text-[13px]">
																				north_east
																			</span>
																		</a>
																	</div>
																</div>
															</div>
														</div>
													)}
												</For>
											</div>
										</Show>
									</div>
								</Show>

								{/* ── TAB 5: TOKENS, STAKING, .TON DNS & OTHER NFTS ──────────────────── */}
								<Show when={activeTab() === 'assets'}>
									<div class="flex flex-col gap-3.5">
										{/* Verified Jettons */}
										<div class="frag-card p-4 flex flex-col gap-2.5">
											<div class="flex items-center justify-between">
												<h3 class="text-[14px] font-bold text-white">
													{layaT(WALLET_XRAY_I18N.jettons)} ({w().tokens.length})
												</h3>
												<span class="text-[12px] font-mono text-[#5aec8c]" dir="ltr">
													${formatEnUsd(w().summary.jettons_usd, 2)}
												</span>
											</div>
											<Show
												when={w().tokens.length > 0}
												fallback={
													<p class="text-[12px] text-[#8c9aa9]">
														{layaT(WALLET_XRAY_I18N.emptyTab)}
													</p>
												}
											>
												<div class="flex flex-col gap-1.5">
													<For each={w().tokens}>
														{(tok) => (
															<div
																class="bg-[#1a2026] rounded-[8px] px-3 py-2 flex items-center justify-between gap-2"
																dir="ltr"
															>
																<div class="flex items-center gap-2.5 min-w-0">
																	<Show
																		when={tok.image_url}
																		fallback={
																			<div class="w-8 h-8 rounded-full bg-[#242e38] flex items-center justify-center text-[11px] font-bold text-[#4db2ff]">
																				{tok.symbol.slice(0, 3)}
																			</div>
																		}
																	>
																		<img
																			src={tok.image_url}
																			alt={tok.symbol}
																			class="w-8 h-8 rounded-full object-cover shrink-0"
																		/>
																	</Show>
																	<div class="min-w-0">
																		<div class="text-[13px] font-bold text-white truncate">
																			{tok.symbol}{' '}
																			<span class="text-[11px] font-normal text-[#8c9aa9]">
																				{tok.name}
																			</span>
																		</div>
																		<div class="text-[11px] font-mono text-[#8c9aa9]">
																			{formatEnNumber(tok.balance, 4)} @ $
																			{formatEnUsd(tok.price_usd, 4)}
																		</div>
																	</div>
																</div>
																<div class="text-end shrink-0">
																	<div class="text-[13px] font-bold text-white font-mono">
																		${formatEnUsd(tok.value_usd, 2)}
																	</div>
																	<Show when={tok.diff_24h}>
																		<div
																			class={`text-[10.5px] font-mono ${
																				(tok.diff_24h || '').startsWith('-')
																					? 'text-[#ff5863]'
																					: 'text-[#5aec8c]'
																			}`}
																		>
																			{tok.diff_24h}
																		</div>
																	</Show>
																</div>
															</div>
														)}
													</For>
												</div>
											</Show>
										</div>

										{/* Staking Pools */}
										<Show when={w().staking_pools.length > 0}>
											<div class="frag-card p-4 flex flex-col gap-2">
												<h3 class="text-[14px] font-bold text-white">
													{layaT(WALLET_XRAY_I18N.stakingTitle)}
												</h3>
												<For each={w().staking_pools}>
													{(pool) => (
														<div
															class="bg-[#1a2026] rounded-[8px] px-3 py-2 flex items-center justify-between text-[12px] font-mono"
															dir="ltr"
														>
															<a
																href={`https://tonviewer.com/${encodeURIComponent(pool.pool_address)}`}
																target="_blank"
																rel="noreferrer"
																class="text-[#4db2ff] hover:underline"
															>
																{shortAddr(pool.pool_address)} ↗
															</a>
															<span class="text-[#5aec8c] font-bold">
																{formatEnNumber(pool.total_ton, 2)} TON ($
																{formatEnUsd(pool.total_usd, 0)})
															</span>
														</div>
													)}
												</For>
											</div>
										</Show>

										{/* .ton DNS Domains */}
										<Show when={w().ton_domains.length > 0}>
											<div class="frag-card p-4 flex flex-col gap-2">
												<h3 class="text-[14px] font-bold text-white">
													{layaT(WALLET_XRAY_I18N.tonDomainsTitle)} ({w().ton_domains.length})
												</h3>
												<div class="flex flex-wrap gap-1.5" dir="ltr">
													<For each={w().ton_domains}>
														{(dom) => (
															<a
																href={`https://tonviewer.com/${encodeURIComponent(dom.nft_address)}`}
																target="_blank"
																rel="noreferrer"
																class="px-3 py-1.5 rounded-[7px] bg-[#1a2026] hover:bg-[#242e38] border border-white/[0.06] text-[12px] font-mono text-[#5aec8c] inline-flex items-center gap-1.5"
															>
																<span>{dom.domain}</span>
																<Show when={dom.is_primary_dns}>
																	<span class="text-[9.5px] px-1 rounded bg-[#4db2ff]/20 text-[#4db2ff]">
																		PRIMARY
																	</span>
																</Show>
															</a>
														)}
													</For>
												</div>
											</div>
										</Show>

										{/* Other NFT Collections */}
										<Show when={w().other_nft_groups.length > 0}>
											<div class="frag-card p-4 flex flex-col gap-2.5">
												<h3 class="text-[14px] font-bold text-white">
													{layaT(WALLET_XRAY_I18N.otherNftsTitle)} ({w().other_nfts.length})
												</h3>
												<div class="grid grid-cols-1 sm:grid-cols-2 gap-2">
													<For each={w().other_nft_groups}>
														{(grp) => (
															<div class="bg-[#1a2026] rounded-[8px] p-2.5 flex items-center justify-between gap-2">
																<div class="flex items-center gap-2 min-w-0">
																	<Show when={grp.sample_image}>
																		<img
																			src={grp.sample_image}
																			alt={grp.collection_name}
																			class="w-8 h-8 rounded-[6px] object-cover shrink-0"
																		/>
																	</Show>
																	<span class="text-[12.5px] font-semibold text-white truncate">
																		{grp.collection_name}
																	</span>
																</div>
																<span class="px-2 py-0.5 rounded bg-white/10 text-[11px] font-mono text-[#c7d0d9] shrink-0">
																	{grp.count}x
																</span>
															</div>
														)}
													</For>
												</div>
											</div>
										</Show>
									</div>
								</Show>

								{/* ── TAB 6: DECODED ACTIVITY TIMELINE ───────────────────────────────── */}
								<Show when={activeTab() === 'timeline'}>
									<div class="frag-card p-4 flex flex-col gap-3">
										<div class="flex items-center gap-1.5 overflow-x-auto no-scrollbar">
											{(
												[
													{ id: 'all' as TimelineFilter, label: layaT(WALLET_XRAY_I18N.filterAll) },
													{ id: 'stars' as TimelineFilter, label: '⭐ Stars' },
													{ id: 'premium' as TimelineFilter, label: '👑 Premium' },
													{ id: 'ads' as TimelineFilter, label: '📣 Ads' },
													{ id: 'creator_reward' as TimelineFilter, label: '💰 Revenue' },
													{ id: 'fragment' as TimelineFilter, label: '🔨 Fragment' },
													{ id: 'defi' as TimelineFilter, label: '🔄 TON / DeFi' },
												] as const
											).map((f) => (
												<button
													type="button"
													onClick={() => setTimelineFilter(f.id)}
													class={`h-8 px-2.5 rounded-[7px] text-[11.5px] font-semibold shrink-0 cursor-pointer transition-colors ${
														timelineFilter() === f.id
															? 'bg-[#4db2ff] text-[#0c141c]'
															: 'bg-[#242e38] text-[#c7d0d9] hover:bg-[#2d3945]'
													}`}
												>
													{f.label}
												</button>
											))}
										</div>

										<Show
											when={filteredTimeline().length > 0}
											fallback={
												<p class="text-[12.5px] text-[#8c9aa9] text-center py-6">
													{layaT(WALLET_XRAY_I18N.emptyTab)}
												</p>
											}
										>
											<div class="flex flex-col gap-1.5">
												<For each={filteredTimeline()}>
													{(ev) => {
														const st = timelineStyle(ev.category);
														return (
															<a
																href={`https://tonviewer.com/transaction/${ev.event_id}`}
																target="_blank"
																rel="noreferrer"
																class="bg-[#1a2026] hover:bg-[#202830] rounded-[8px] px-3 py-2.5 flex items-center justify-between gap-2.5 transition-colors"
																dir="ltr"
															>
																<div class="flex items-center gap-2.5 min-w-0">
																	<div
																		class="w-8 h-8 rounded-[8px] flex items-center justify-center shrink-0"
																		style={{
																			color: st.color,
																			'background-color': `${st.color}18`,
																		}}
																	>
																		<span class="material-symbols-outlined text-[17px]">
																			{st.icon}
																		</span>
																	</div>
																	<div class="min-w-0">
																		<div class="text-[12.5px] font-semibold text-white truncate">
																			{ev.title}
																		</div>
																		<div class="text-[10.5px] text-[#8c9aa9] truncate">
																			{formatDateTime(ev.timestamp)}
																			<Show when={ev.subtitle}> • {ev.subtitle}</Show>
																		</div>
																	</div>
																</div>
																<Show when={(ev.amount_ton || 0) > 0}>
																	<div class="text-end shrink-0 font-mono">
																		<div
																			class={`text-[12.5px] font-bold ${
																				ev.direction === 'in'
																					? 'text-[#5aec8c]'
																					: ev.direction === 'out'
																						? 'text-white'
																						: 'text-[#4db2ff]'
																			}`}
																		>
																			{ev.direction === 'in'
																				? '+'
																				: ev.direction === 'out'
																					? '-'
																					: ''}
																			{formatEnNumber(ev.amount_ton, 2)} TON
																		</div>
																		<Show when={(ev.amount_usd || 0) > 0}>
																			<div class="text-[10px] text-[#8c9aa9]">
																				${formatEnUsd(ev.amount_usd, 0)}
																			</div>
																		</Show>
																	</div>
																</Show>
															</a>
														);
													}}
												</For>
											</div>
										</Show>
									</div>
								</Show>
							</>
						);
					}}
				</Show>
			</div>
		</div>
	);
};
