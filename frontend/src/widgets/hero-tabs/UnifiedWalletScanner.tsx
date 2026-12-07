import { useNavigate } from '@solidjs/router';
import { type Component, createSignal, For, Show } from 'solid-js';
import { giftsApi } from '@/entities/gifts/api/giftsApi.js';
import type { PortfolioScanResponse as GiftsPortfolioResponse } from '@/entities/gifts/model/types.js';
import { type WalletIntelResponse, walletApi } from '@/entities/wallet/index.js';
import { isRtl, t } from '@/shared/i18n/index.js';
import { layaT, WALLET_SHIELD_I18N, WALLET_XRAY_I18N } from '@/shared/i18n/laya-i18n.js';
import { haptic } from '@/shared/lib/haptic.js';
import { TonAmount, TonIcon } from '@/shared/ui/fragment/FragmentPrimitives.js';
import { formatEnNumber, formatEnUsd } from './homeMarketData.js';

interface UnifiedHoldingItem {
	id: string;
	kind: 'username' | 'number' | 'gift';
	label: string;
	valueTon: number;
	route: string;
}

interface UnifiedWalletScannerProps {
	tonUsdRate: number | null;
}

const shortAddr = (addr: string) =>
	addr.length > 14 ? `${addr.slice(0, 6)}…${addr.slice(-5)}` : addr;

export const UnifiedWalletScanner: Component<UnifiedWalletScannerProps> = () => {
	const navigate = useNavigate();

	const [primaryInput, setPrimaryInput] = createSignal('');
	const [scanning, setScanning] = createSignal(false);
	const [errorMsg, setErrorMsg] = createSignal<string | null>(null);
	const [walletIntel, setWalletIntel] = createSignal<WalletIntelResponse | null>(null);
	const [offChainGifts, setOffChainGifts] = createSignal<GiftsPortfolioResponse | null>(null);

	const cleanHandle = (raw: string): string =>
		raw
			.trim()
			.replace(/^https?:\/\/(www\.)?t\.me\//i, '')
			.replace(/^@/, '')
			.split('/')[0]
			.split('?')[0]
			.trim();

	const handleScan = async (e?: Event) => {
		e?.preventDefault();
		const primary = primaryInput().trim();
		if (!primary) return;

		try {
			haptic.impact('medium');
		} catch {}

		setScanning(true);
		setErrorMsg(null);
		setWalletIntel(null);
		setOffChainGifts(null);

		try {
			const intel = await walletApi.getIntel(primary);
			setWalletIntel(intel);
			try {
				haptic.notify('success');
			} catch {}
		} catch (walletErr: unknown) {
			// Fallback: if user entered a non-NFT Telegram username, scan off-chain Telegram profile Gifts
			const handle = cleanHandle(primary);
			const looksLikeHandle = /^[a-zA-Z][a-zA-Z0-9_]{3,31}$/.test(handle);
			if (looksLikeHandle) {
				try {
					const giftData = await giftsApi.scanPortfolio(handle);
					setOffChainGifts(giftData);
					return;
				} catch {
					// Fall through to showing wallet error
				}
			}
			const axiosErr = walletErr as { response?: { data?: { error?: string } } };
			setErrorMsg(axiosErr?.response?.data?.error || t('home.walletError'));
		} finally {
			setScanning(false);
		}
	};

	const resetScan = () => {
		setWalletIntel(null);
		setOffChainGifts(null);
		setErrorMsg(null);
	};

	const topHoldings = (): UnifiedHoldingItem[] => {
		const w = walletIntel();
		if (!w) return [];
		const list: UnifiedHoldingItem[] = [];
		for (const u of w.usernames.slice(0, 6)) {
			list.push({
				id: `u:${u.username}`,
				kind: 'username',
				label: `@${u.username}`,
				valueTon: u.estimated_ton,
				route: `/username?u=${encodeURIComponent(u.username)}`,
			});
		}
		for (const n of w.numbers.slice(0, 6)) {
			const digits = n.number.replace(/[^\d]/g, '');
			list.push({
				id: `n:${digits}`,
				kind: 'number',
				label: n.display_number,
				valueTon: n.estimated_ton,
				route: `/numbers/report?n=${encodeURIComponent(digits)}`,
			});
		}
		for (const g of w.gifts.slice(0, 6)) {
			list.push({
				id: `g:${g.slug}`,
				kind: 'gift',
				label: g.name,
				valueTon: g.estimated_ton,
				route: `/gifts/report?g=${encodeURIComponent(g.slug)}`,
			});
		}
		list.sort((a, b) => b.valueTon - a.valueTon);
		return list.slice(0, 8);
	};

	return (
		<section class="w-full mt-5" aria-label={t('home.walletScannerTitle')}>
			<div class="flex items-center justify-between px-1 mb-2">
				<div class="flex items-center gap-2 min-w-0">
					<span class="material-symbols-outlined text-[18px] text-[#4db2ff] shrink-0">
						account_balance_wallet
					</span>
					<h2 class="text-[15px] font-semibold text-white truncate">
						{t('home.walletScannerTitle')}
					</h2>
				</div>
				<div class="flex items-center gap-2 shrink-0">
					<Show when={walletIntel() || offChainGifts()}>
						<button
							type="button"
							onClick={resetScan}
							class="text-[12px] font-semibold text-[#8c9aa9] hover:text-white transition-colors cursor-pointer"
						>
							{t('home.walletReset')}
						</button>
					</Show>
					<button
						type="button"
						onClick={() => navigate('/wallet')}
						class="text-[11.5px] font-semibold text-[#4db2ff] hover:underline inline-flex items-center gap-0.5 cursor-pointer"
					>
						<span>X-Ray</span>
						<span class="material-symbols-outlined text-[13px]">north_east</span>
					</button>
				</div>
			</div>

			<div class="frag-card p-3.5">
				<p class="text-[12px] text-[#8c9aa9] leading-[1.45] mb-3">
					{layaT(WALLET_XRAY_I18N.pageSubtitle)}
				</p>

				<form onSubmit={handleScan} class="flex flex-col gap-2">
					<div class="w-full bg-[#242e38] hover:bg-[#293440] focus-within:bg-[#293440] rounded-[8px] p-1 flex items-center gap-1.5 transition-colors">
						<input
							type="text"
							value={primaryInput()}
							onInput={(e) => setPrimaryInput(e.currentTarget.value)}
							placeholder={layaT(WALLET_XRAY_I18N.searchPlaceholder)}
							aria-label={layaT(WALLET_XRAY_I18N.searchPlaceholder)}
							dir={primaryInput() ? 'ltr' : isRtl() ? 'rtl' : 'ltr'}
							class="flex-1 min-w-0 bg-transparent text-white text-[12.5px] font-mono placeholder:font-frag-sans placeholder:text-[#8a98a6] focus:outline-none py-1.5 px-2"
							autocomplete="off"
							autocapitalize="off"
							spellcheck={false}
						/>
						<button
							type="submit"
							disabled={scanning() || !primaryInput().trim()}
							class="frag-btn-primary px-3.5 h-8 rounded-[6px] text-[12.5px] font-semibold shrink-0 disabled:opacity-50 cursor-pointer flex items-center gap-1.5"
						>
							<Show when={scanning()}>
								<span class="w-3.5 h-3.5 rounded-full border-2 border-white/30 border-t-white animate-spin" />
							</Show>
							<span>
								{scanning() ? layaT(WALLET_XRAY_I18N.scanning) : layaT(WALLET_XRAY_I18N.scanBtn)}
							</span>
						</button>
					</div>
				</form>

				<Show when={errorMsg()}>
					<p class="mt-2.5 text-[12px] text-[#ff5c6c]">{errorMsg()}</p>
				</Show>

				{/* Rich Deep Wallet X-Ray Preview */}
				<Show when={walletIntel()}>
					{(w) => {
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
							<div class="mt-3.5 pt-3.5 border-t border-white/[0.07] flex flex-col gap-3">
								{/* Identity + Total Net Worth Header */}
								<div class="bg-[#1a2026] rounded-[8px] px-3 py-2.5 flex flex-wrap items-center justify-between gap-2">
									<div class="flex items-center gap-2.5 min-w-0">
										<Show when={w().telegram_identity.avatar_url}>
											<img
												src={w().telegram_identity.avatar_url}
												alt={w().telegram_identity.primary_name || w().address}
												class="w-9 h-9 rounded-full object-cover border border-white/15 shrink-0"
											/>
										</Show>
										<div class="min-w-0">
											<div class="flex items-center gap-1.5" dir="ltr">
												<span class="text-[13px] font-bold text-white truncate max-w-[160px]">
													{w().telegram_identity.primary_name || shortAddr(w().address)}
												</span>
												<span class="px-1.5 py-0.2 rounded bg-[#4db2ff]/18 text-[#4db2ff] text-[9.5px] font-bold">
													{w().collector_tier.replace(/_/g, ' ')}
												</span>
											</div>
											<div
												class="flex items-center gap-1.5 text-[11px] text-[#8c9aa9] mt-0.5 font-mono"
												dir="ltr"
											>
												<span>
													{formatEnNumber(w().summary.liquid_ton, 1)} TON
													<Show when={w().summary.staked_ton > 0}>
														{' '}
														+ {formatEnNumber(w().summary.staked_ton, 0)} Staked
													</Show>
													<Show when={w().summary.jettons_usd > 1}>
														{' '}
														+ ${formatEnUsd(w().summary.jettons_usd, 0)}
													</Show>
												</span>
											</div>
										</div>
									</div>

									<TonAmount
										value={formatEnNumber(w().summary.total_net_worth_ton, 1)}
										usd={`$${formatEnUsd(w().summary.total_net_worth_usd, 0)}`}
										size="lg"
										class="items-end"
									/>
								</div>

								{/* 3-Vertical Collectible Breakdown (Now includes On-Chain Gifts!) */}
								<div class="grid grid-cols-3 gap-2">
									<div class="bg-[#242e38] rounded-[6px] p-2.5 flex flex-col gap-0.5">
										<span class="text-[11px] text-[#8c9aa9] truncate">
											{t('home.walletUsernames')}
										</span>
										<span
											class="inline-flex items-center gap-1 text-[13px] font-semibold text-white tabular-nums"
											dir="ltr"
										>
											<TonIcon size={11} color="#4db2ff" />
											{formatEnNumber(w().summary.usernames_ton, 0)}
										</span>
										<span class="text-[10.5px] text-[#4db2ff] font-mono tabular-nums" dir="ltr">
											{w().summary.usernames_count}x · {w().telegram_identity.registered_count} TG
										</span>
									</div>

									<div class="bg-[#242e38] rounded-[6px] p-2.5 flex flex-col gap-0.5">
										<span class="text-[11px] text-[#8c9aa9] truncate">
											{t('home.walletNumbers')}
										</span>
										<span
											class="inline-flex items-center gap-1 text-[13px] font-semibold text-white tabular-nums"
											dir="ltr"
										>
											<TonIcon size={11} color="#5aec8c" />
											{formatEnNumber(w().summary.numbers_ton, 0)}
										</span>
										<span class="text-[10.5px] text-[#8c9aa9] font-mono tabular-nums" dir="ltr">
											{w().summary.numbers_count}x
										</span>
									</div>

									<div class="bg-[#242e38] rounded-[6px] p-2.5 flex flex-col gap-0.5">
										<span class="text-[11px] text-[#8c9aa9] truncate">{t('home.walletGifts')}</span>
										<span
											class="inline-flex items-center gap-1 text-[13px] font-semibold text-white tabular-nums"
											dir="ltr"
										>
											<TonIcon size={11} color="#ff9953" />
											{formatEnNumber(w().summary.gifts_ton, 0)}
										</span>
										<span class="text-[10.5px] text-[#ff9953] font-mono tabular-nums" dir="ltr">
											{w().summary.gifts_count}x
										</span>
									</div>
								</div>

								{/* Telegram Economy On-Chain Pulse Strip */}
								<div class="grid grid-cols-2 sm:grid-cols-4 gap-1.5">
									<div class="bg-[#1a2026] rounded-[7px] px-2.5 py-2 border border-white/[0.05]">
										<span class="text-[10px] text-[#facc15] font-semibold block truncate">
											⭐ {layaT(WALLET_XRAY_I18N.starsTitle)}
										</span>
										<span
											class="text-[12.5px] font-bold text-white font-mono block mt-0.5"
											dir="ltr"
										>
											{formatEnNumber(w().telegram_economy.stars.total_stars, 0)}
										</span>
										<span class="text-[10px] text-[#8c9aa9] font-mono" dir="ltr">
											{formatEnNumber(w().telegram_economy.stars.total_ton, 1)} TON
										</span>
									</div>

									<div class="bg-[#1a2026] rounded-[7px] px-2.5 py-2 border border-white/[0.05]">
										<span class="text-[10px] text-[#c084fc] font-semibold block truncate">
											👑 {layaT(WALLET_XRAY_I18N.premiumTitle)}
										</span>
										<span
											class="text-[12.5px] font-bold text-white font-mono block mt-0.5"
											dir="ltr"
										>
											{w().telegram_economy.premium.purchase_count}x (
											{w().telegram_economy.premium.total_months}m)
										</span>
										<span class="text-[10px] text-[#8c9aa9] font-mono" dir="ltr">
											{formatEnNumber(w().telegram_economy.premium.total_ton, 1)} TON
										</span>
									</div>

									<div class="bg-[#1a2026] rounded-[7px] px-2.5 py-2 border border-white/[0.05]">
										<span class="text-[10px] text-[#38bdf8] font-semibold block truncate">
											📣 {layaT(WALLET_XRAY_I18N.adsTitle)}
										</span>
										<span
											class="text-[12.5px] font-bold text-white font-mono block mt-0.5"
											dir="ltr"
										>
											{formatEnNumber(w().telegram_economy.ads.total_ton, 1)} TON
										</span>
										<span class="text-[10px] text-[#8c9aa9] font-mono" dir="ltr">
											{w().telegram_economy.ads.topup_count}x
										</span>
									</div>

									<div class="bg-[#1a2026] rounded-[7px] px-2.5 py-2 border border-white/[0.05]">
										<span class="text-[10px] text-[#5aec8c] font-semibold block truncate">
											💰 {layaT(WALLET_XRAY_I18N.creatorTitle)}
										</span>
										<span
											class="text-[12.5px] font-bold text-[#5aec8c] font-mono block mt-0.5"
											dir="ltr"
										>
											+{formatEnNumber(w().telegram_economy.creator_revenue.total_ton, 1)} TON
										</span>
										<span class="text-[10px] text-[#8c9aa9] font-mono" dir="ltr">
											{w().telegram_economy.creator_revenue.total_count}x
										</span>
									</div>
								</div>

								{/* Active Telegram Accounts Preview */}
								<Show when={w().telegram_identity.registered_accounts.length > 0}>
									<div class="bg-[#1a2026] rounded-[8px] px-3 py-2 flex flex-col gap-1.5">
										<span class="text-[11px] font-semibold text-[#5aec8c] inline-flex items-center gap-1">
											<span class="material-symbols-outlined text-[14px]">verified_user</span>
											{layaT(WALLET_XRAY_I18N.registeredTitle)} (
											{w().telegram_identity.registered_count})
										</span>
										<div class="flex flex-wrap gap-1.5" dir="ltr">
											<For each={w().telegram_identity.registered_accounts.slice(0, 6)}>
												{(acc) => (
													<a
														href={acc.telegram_url}
														target="_blank"
														rel="noreferrer"
														class="px-2 py-0.5 rounded-[5px] bg-[#242e38] hover:bg-[#2d3945] text-[11px] font-mono text-white inline-flex items-center gap-1"
													>
														<span class="text-[#4db2ff]">@{acc.username}</span>
														<Show when={acc.display_title}>
															<span class="text-[#8c9aa9] truncate max-w-[90px]">
																{acc.display_title}
															</span>
														</Show>
													</a>
												)}
											</For>
										</div>
									</div>
								</Show>

								{/* Security Shield Summary Strip */}
								<Show when={w().security}>
									{(sec) => (
										<div
											class="bg-[#1a2026] rounded-[8px] px-3 py-2 border-s-[3px] flex items-center justify-between gap-2"
											style={{ 'border-inline-start-color': secColor() }}
										>
											<div class="flex items-center gap-1.5 min-w-0">
												<span
													class="material-symbols-outlined text-[16px] shrink-0"
													style={{ color: secColor() }}
												>
													{secLevel() === 'critical'
														? 'gpp_bad'
														: secLevel() === 'caution'
															? 'gpp_maybe'
															: 'verified_user'}
												</span>
												<span class="text-[11.5px] font-semibold text-white truncate">
													{layaT(WALLET_SHIELD_I18N.title)} ·{' '}
													{sec()
														.wallet_version.replace(/^wallet_/i, 'Wallet ')
														.toUpperCase()}
												</span>
											</div>
											<span
												class="px-2 py-0.5 rounded-[4px] text-[10px] font-bold shrink-0"
												style={{
													color: secColor(),
													'background-color': `${secColor()}1a`,
												}}
											>
												{secLevel().toUpperCase()}
											</span>
										</div>
									)}
								</Show>

								{/* Top Holdings Chips */}
								<Show when={topHoldings().length > 0}>
									<div class="flex flex-col gap-1.5">
										<span class="text-[11.5px] font-semibold text-[#8c9aa9]">
											{t('home.walletTopHoldings')}
										</span>
										<div class="flex flex-wrap gap-1.5">
											<For each={topHoldings()}>
												{(item) => (
													<button
														type="button"
														onClick={() => {
															try {
																haptic.selection();
															} catch {}
															navigate(item.route);
														}}
														class="h-7 px-2.5 rounded-[6px] bg-[#242e38] hover:bg-[#293440] text-[11.5px] text-white font-medium inline-flex items-center gap-1.5 transition-colors cursor-pointer"
														dir="ltr"
													>
														<span
															class={`w-1.5 h-1.5 rounded-full shrink-0 ${
																item.kind === 'number'
																	? 'bg-[#5aec8c]'
																	: item.kind === 'gift'
																		? 'bg-[#ff9953]'
																		: 'bg-[#4db2ff]'
															}`}
														/>
														<span class="truncate max-w-[140px]">{item.label}</span>
														<Show when={item.valueTon > 0}>
															<span class="text-[#8c9aa9] tabular-nums">
																{formatEnNumber(item.valueTon, 0)}
															</span>
														</Show>
													</button>
												)}
											</For>
										</div>
									</div>
								</Show>

								{/* Full Dedicated X-Ray Page CTA */}
								<button
									type="button"
									onClick={() => {
										try {
											haptic.impact('medium');
										} catch {}
										navigate(`/wallet?address=${encodeURIComponent(w().address)}`);
									}}
									class="w-full h-10 rounded-[8px] bg-[#4db2ff]/14 hover:bg-[#4db2ff]/22 border border-[#4db2ff]/35 text-[#4db2ff] text-[12px] font-bold flex items-center justify-center gap-1.5 transition-colors cursor-pointer px-3"
								>
									<span class="material-symbols-outlined text-[16px]">radar</span>
									<span class="truncate">{layaT(WALLET_XRAY_I18N.openFullXray)}</span>
									<span class="material-symbols-outlined text-[15px]">
										{isRtl() ? 'arrow_back' : 'arrow_forward'}
									</span>
								</button>
							</div>
						);
					}}
				</Show>

				{/* Off-chain Regular Username Gift Fallback */}
				<Show when={offChainGifts()}>
					{(g) => (
						<div class="mt-3.5 pt-3.5 border-t border-white/[0.07] flex flex-col gap-2.5">
							<div class="flex items-center justify-between bg-[#1a2026] rounded-[8px] px-3 py-2.5">
								<div class="flex flex-col">
									<span class="text-[11.5px] text-[#8c9aa9]">@{g().username}</span>
									<span class="text-[12px] text-[#ff9953] font-semibold">
										{g().total_gifts_count} Telegram Gifts
									</span>
								</div>
								<TonAmount
									value={formatEnNumber(g().total_portfolio_value_gram, 1)}
									usd={`$${formatEnUsd(g().total_portfolio_value_usd, 0)}`}
									size="lg"
									class="items-end"
								/>
							</div>
							<button
								type="button"
								onClick={() =>
									navigate(`/gifts/portfolio?u=${encodeURIComponent(g().username || '')}`)
								}
								class="w-full h-9 rounded-[8px] bg-[#242e38] hover:bg-[#2d3945] text-[#4db2ff] text-[12px] font-semibold cursor-pointer"
							>
								{t('home.walletTopHoldings')} →
							</button>
						</div>
					)}
				</Show>
			</div>
		</section>
	);
};
