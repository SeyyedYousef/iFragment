import { type Component, createEffect, createSignal, For, onCleanup, Show } from 'solid-js';
import { Portal } from 'solid-js/web';
import { creditsApi, type IntelCreditBatchSummary } from '@/entities/intel/api/creditsApi.js';
import { isRtl, t } from '@/shared/i18n/index.js';
import { haptic } from '@/shared/lib/haptic.js';
import type { PaywallVertical } from './theme.js';
import { useWallet } from './useWallet.js';

interface CreditStoreSheetProps {
	open: boolean;
	onClose: () => void;
	vertical?: PaywallVertical;
	initialTab?: 'stars' | 'free' | 'expiry';
}

type Tab = 'stars' | 'free' | 'expiry';

const tg = () =>
	typeof window !== 'undefined'
		? (
				window as unknown as {
					Telegram?: {
						WebApp?: {
							openInvoice?: (url: string, callback?: (status: string) => void) => void;
							openTelegramLink?: (url: string) => void;
						};
					};
				}
			).Telegram?.WebApp
		: undefined;

export const CreditStoreSheet: Component<CreditStoreSheetProps> = (props) => {
	const wallet = useWallet();
	const [tab, setTab] = createSignal<Tab>(props.initialTab ?? 'stars');
	const [pendingPack, setPendingPack] = createSignal<string | null>(null);
	const [purchaseError, setPurchaseError] = createSignal<string | null>(null);
	const [purchaseSuccess, setPurchaseSuccess] = createSignal<boolean>(false);
	let pollTimer: ReturnType<typeof setInterval> | undefined;

	createEffect(() => {
		if (props.open && props.initialTab) {
			setTab(props.initialTab);
		}
	});

	onCleanup(() => {
		clearInterval(pollTimer);
	});

	const startBalancePolling = (baseline: number) => {
		clearInterval(pollTimer);
		let tries = 0;
		pollTimer = setInterval(() => {
			wallet.refetch();
			tries += 1;
			if ((wallet.balance() !== null && wallet.balance()! > baseline) || tries > 30) {
				clearInterval(pollTimer);
				setPendingPack(null);
				if (wallet.balance() !== null && wallet.balance()! > baseline) {
					setPurchaseSuccess(true);
					try {
						haptic.notify('success');
					} catch {}
				}
			}
		}, 2000);
	};

	const buyPack = async (packId: string) => {
		try {
			haptic.impact('medium');
		} catch {}
		setPendingPack(packId);
		setPurchaseError(null);
		setPurchaseSuccess(false);
		try {
			const res = await creditsApi.purchaseCredits('stars', packId);
			if (res.invoice_link) {
				const baseline = wallet.balance() ?? 0;
				const webApp = tg();
				if (webApp?.openInvoice) {
					webApp.openInvoice(res.invoice_link, (status: string) => {
						if (status === 'paid') {
							setPurchaseSuccess(true);
							wallet.refetch();
							try {
								haptic.notify('success');
							} catch {}
							startBalancePolling(baseline);
						} else if (status === 'cancelled' || status === 'failed') {
							clearInterval(pollTimer);
							setPendingPack(null);
							if (status === 'failed') {
								setPurchaseError(t('paywall.store_config_error'));
							}
						}
					});
					startBalancePolling(baseline);
				} else if (typeof window !== 'undefined') {
					window.open(res.invoice_link, '_blank');
					startBalancePolling(baseline);
				}
			} else {
				setPendingPack(null);
				wallet.refetch();
			}
		} catch (err) {
			setPendingPack(null);
			setPurchaseError(err instanceof Error ? err.message : String(err));
		}
	};

	const close = () => {
		clearInterval(pollTimer);
		setPendingPack(null);
		props.onClose();
	};

	const openGroup = () => {
		try {
			haptic.impact('medium');
		} catch {}
		const webApp = tg();
		if (webApp?.openTelegramLink) {
			webApp.openTelegramLink('https://t.me/FragmentInvestors');
		} else {
			window.open('https://t.me/FragmentInvestors', '_blank');
		}
	};

	const goToLeaderboard = () => {
		try {
			haptic.impact('medium');
		} catch {}
		close();
		if (typeof window !== 'undefined') {
			window.location.hash = '#/leaderboard';
		}
	};

	const sourceLabel = (source: string) => {
		switch (source) {
			case 'group_message':
				return t('paywall.source_group_message');
			case 'daily_boost_reward':
				return t('paywall.source_daily_boost_reward');
			case 'stars_pack':
				return t('paywall.source_stars_pack');
			case 'season_prize':
				return t('paywall.source_season_prize');
			case 'referral':
				return t('paywall.source_referral');
			case 'owner_panel':
				return t('paywall.source_owner_panel');
			default:
				return t('paywall.source_default');
		}
	};

	const formatBatchRemainingTime = (batch: IntelCreditBatchSummary) => {
		const hrs = Math.max(1, batch.hours_left || 1);
		if (hrs >= 24) {
			const d = Math.floor(hrs / 24);
			const h = hrs % 24;
			return t('paywall.expiry_left_days', { days: d, hours: h });
		}
		return t('paywall.expiry_left_hours', { hours: hrs });
	};

	return (
		<Show when={props.open}>
			<Portal>
				<div
					class="fixed inset-0 z-[140]"
					role="dialog"
					aria-modal="true"
					dir={isRtl() ? 'rtl' : 'ltr'}
				>
					<button
						type="button"
						aria-label="close"
						onClick={close}
						class="absolute inset-0 bg-black/70 backdrop-blur-sm"
					/>
					<div
						class="paywall-sheet frag-sheet absolute inset-x-0 bottom-0 mx-auto max-w-[480px] max-h-[86vh] overflow-y-auto rounded-t-[16px] px-4 pb-8 pt-3"
						style={{ animation: 'sheet-up 240ms cubic-bezier(0.16, 1, 0.3, 1) both' }}
					>
						<div class="mx-auto mb-3 h-1 w-9 rounded-full bg-white/15" />

						<div class="mb-3.5 flex items-center justify-between gap-3">
							<h2 class="text-[16px] font-semibold tracking-[-0.01em] text-white">
								{t('paywall.store_title')}
							</h2>
							<button
								type="button"
								onClick={close}
								class="flex h-8 w-8 items-center justify-center rounded-[6px] bg-[#242e38] hover:bg-[#293440] text-[#8c9aa9] hover:text-white cursor-pointer"
							>
								<span class="material-symbols-outlined text-[18px]">close</span>
							</button>
						</div>

						{/* Fragment 3-Tab Segmented Bar (Stars | Free | Vault & Expiry) */}
						<div class="mb-3.5 grid grid-cols-3 gap-1 rounded-[8px] bg-[#1a2026] p-1">
							<button
								type="button"
								onClick={() => {
									try {
										haptic.selection();
									} catch {}
									setTab('stars');
								}}
								class={`flex items-center justify-center gap-1 rounded-[6px] py-2 px-1 text-[11.5px] font-semibold transition-colors cursor-pointer ${
									tab() === 'stars' ? 'bg-[#293440] text-white' : 'text-[#8c9aa9] hover:text-white'
								}`}
							>
								<span
									class="material-symbols-outlined text-[14px] text-[#ff9953]"
									style={{ 'font-variation-settings': '"FILL" 1' }}
								>
									star
								</span>
								<span class="truncate">{t('paywall.store_stars_tab')}</span>
							</button>
							<button
								type="button"
								onClick={() => {
									try {
										haptic.selection();
									} catch {}
									setTab('free');
								}}
								class={`flex items-center justify-center gap-1 rounded-[6px] py-2 px-1 text-[11.5px] font-semibold transition-colors cursor-pointer ${
									tab() === 'free' ? 'bg-[#293440] text-white' : 'text-[#8c9aa9] hover:text-white'
								}`}
							>
								<span class="material-symbols-outlined text-[14px] text-[#5aec8c]">bolt</span>
								<span class="truncate">{t('paywall.store_free_tab')}</span>
							</button>
							<button
								type="button"
								onClick={() => {
									try {
										haptic.selection();
									} catch {}
									setTab('expiry');
								}}
								class={`flex items-center justify-center gap-1 rounded-[6px] py-2 px-1 text-[11.5px] font-semibold transition-colors cursor-pointer ${
									tab() === 'expiry' ? 'bg-[#293440] text-white' : 'text-[#8c9aa9] hover:text-white'
								}`}
							>
								<span class="material-symbols-outlined text-[14px] text-[#4db2ff]">schedule</span>
								<span class="truncate">{t('paywall.store_expiry_tab')}</span>
							</button>
						</div>

						<Show when={purchaseSuccess()}>
							<div class="mb-3 flex items-center gap-2 rounded-[8px] bg-[#5aec8c]/10 px-3.5 py-2.5 text-[12.5px] font-medium text-[#5aec8c]">
								<span class="material-symbols-outlined text-[17px] shrink-0">check_circle</span>
								<span class="font-mono tabular-nums">
									{t('paywall.credit_unit')} — {wallet.balance() ?? 0}
								</span>
							</div>
						</Show>

						<Show when={purchaseError()}>
							<div class="mb-3 rounded-[8px] bg-[#ff5863]/10 p-3 text-[12px] font-medium text-[#ff5863]">
								{purchaseError()}
							</div>
						</Show>

						{/* Vault & Expiry Tab */}
						<Show when={tab() === 'expiry'}>
							<div class="space-y-3">
								{/* Policy Summary */}
								<div class="rounded-[8px] bg-[#242e38] border border-[#2f3c4a] p-3 text-[11.5px] leading-relaxed text-[#cbd7e5] flex items-start gap-2.5">
									<span class="material-symbols-outlined text-[17px] text-[#4db2ff] shrink-0 mt-0.5">
										hourglass_top
									</span>
									<span>
										{t('paywall.expiry_policy_banner', {
											rewardDays: wallet.rewardExpiryDays(),
											purchasedDays: wallet.purchasedExpiryDays(),
										})}
									</span>
								</div>

								{/* Expiring Soon Urgent Callout */}
								<Show when={wallet.expiringSoonAmount() > 0}>
									<div class="rounded-[8px] bg-[#ff9953]/12 border border-[#ff9953]/30 p-3 text-[12px] font-medium text-[#ffad70] flex items-start gap-2">
										<span class="material-symbols-outlined text-[17px] shrink-0 mt-0.5">
											warning
										</span>
										<span>
											{t('paywall.expiry_soon_callout', { count: wallet.expiringSoonAmount() })}
										</span>
									</div>
								</Show>

								{/* Recently Expired Notice */}
								<Show when={wallet.recentlyExpiredAmount() > 0}>
									<div class="rounded-[8px] bg-[#ff5863]/10 border border-[#ff5863]/25 px-3 py-2.5 text-[11.5px] text-[#ff8690] flex items-center gap-2">
										<span class="material-symbols-outlined text-[16px] shrink-0">history</span>
										<span>
											{t('paywall.expiry_recently_expired', {
												count: wallet.recentlyExpiredAmount(),
											})}
										</span>
									</div>
								</Show>

								{/* Active Batches FIFO List */}
								<div class="space-y-1.5">
									<div class="flex items-center justify-between px-0.5">
										<span class="text-[12px] font-semibold text-[#8c9aa9]">
											{t('paywall.expiry_batches_title')}
										</span>
										<span class="text-[12px] font-mono font-bold text-white tabular-nums">
											{wallet.balance() ?? 0} {t('paywall.credit_unit')}
										</span>
									</div>

									<Show
										when={wallet.batches().length > 0}
										fallback={
											<div class="rounded-[8px] bg-[#242e38] p-4 text-center text-[12px] text-[#8c9aa9]">
												{t('paywall.expiry_no_batches')}
											</div>
										}
									>
										<div class="space-y-1.5 max-h-[260px] overflow-y-auto pr-0.5">
											<For each={wallet.batches()}>
												{(batch, idx) => {
													const isUrgent = () => batch.hours_left > 0 && batch.hours_left <= 24;
													const isSoon = () => batch.hours_left > 24 && batch.hours_left <= 72;
													return (
														<div class="rounded-[8px] bg-[#242e38] px-3 py-2.5 flex items-center justify-between gap-2">
															<div class="min-w-0">
																<div class="flex items-center gap-1.5 flex-wrap">
																	<span class="text-[12.5px] font-semibold text-white truncate">
																		{sourceLabel(batch.source)}
																	</span>
																	<Show when={idx() === 0}>
																		<span class="rounded-[4px] bg-[#4db2ff]/15 px-1.5 py-0.5 text-[10px] font-semibold text-[#4db2ff]">
																			{t('paywall.expiry_spent_first')}
																		</span>
																	</Show>
																</div>
																<Show when={batch.expires_at}>
																	<span
																		class={`mt-0.5 inline-block font-mono text-[11px] font-medium tabular-nums ${
																			isUrgent()
																				? 'text-[#ff5863]'
																				: isSoon()
																					? 'text-[#ff9953]'
																					: 'text-[#8c9aa9]'
																		}`}
																	>
																		{formatBatchRemainingTime(batch)}
																	</span>
																</Show>
															</div>

															<div class="shrink-0 text-end">
																<span class="font-mono text-[13.5px] font-bold text-white tabular-nums">
																	{batch.remaining}
																	<span class="text-[#8c9aa9] text-[11px] font-normal">
																		/{batch.amount}
																	</span>
																</span>
															</div>
														</div>
													);
												}}
											</For>
										</div>
									</Show>
								</div>
							</div>
						</Show>

						{/* Stars & Free Tabs */}
						<Show when={tab() !== 'expiry'}>
							<Show
								when={!wallet.configFailed()}
								fallback={
									<div class="rounded-[8px] bg-[#ff5863]/10 p-4 text-center">
										<p class="text-[12px] font-medium text-[#ff5863]">
											{t('paywall.store_config_error')}
										</p>
										<button
											type="button"
											onClick={() => wallet.refetch()}
											class="mt-2.5 rounded-[6px] frag-btn-secondary px-4 py-1.5 text-[12px] font-semibold text-white"
										>
											{t('paywall.retry')}
										</button>
									</div>
								}
							>
								<Show
									when={wallet.config()}
									fallback={
										<div class="space-y-2" aria-hidden="true">
											<div class="h-14 animate-pulse rounded-[8px] bg-[#242e38]" />
											<div class="h-14 animate-pulse rounded-[8px] bg-[#242e38]" />
											<div class="h-14 animate-pulse rounded-[8px] bg-[#242e38]" />
										</div>
									}
								>
									{/* Stars Package List */}
									<Show when={tab() === 'stars'}>
										<div class="space-y-2">
											<For each={wallet.config()?.packs ?? []}>
												{(pack) => (
													<button
														type="button"
														disabled={pendingPack() !== null}
														onClick={() => buyPack(pack.id)}
														class={`flex w-full items-center justify-between gap-3 rounded-[8px] p-3 text-start transition-colors disabled:opacity-50 cursor-pointer ${
															pack.popular
																? 'bg-[#242e38] hover:bg-[#293440] border-2 border-[#4db2ff]'
																: 'bg-[#242e38] hover:bg-[#293440]'
														}`}
													>
														<div class="flex items-center gap-3 min-w-0">
															<span
																class="material-symbols-outlined text-[20px] text-[#ff9953] shrink-0"
																style={{ 'font-variation-settings': '"FILL" 1' }}
															>
																star
															</span>
															<div class="min-w-0">
																<div class="flex items-center gap-1.5 flex-wrap">
																	<span class="font-mono text-[15px] font-semibold text-white tabular-nums">
																		{pack.credits + pack.bonus_credits}
																	</span>
																	<span class="text-[12.5px] font-medium text-[#8c9aa9]">
																		{t('paywall.credit_unit')}
																	</span>
																	<Show when={pack.bonus_credits > 0}>
																		<span class="rounded-[4px] bg-[#5aec8c]/10 px-1.5 py-0.5 font-mono text-[10.5px] font-semibold text-[#5aec8c] tabular-nums">
																			+{pack.bonus_credits}
																		</span>
																	</Show>
																</div>
																<Show when={pack.popular}>
																	<div class="mt-0.5 text-[11px] font-medium text-[#4db2ff]">
																		{t('paywall.pack_popular')}
																	</div>
																</Show>
																<Show when={pack.best_value}>
																	<div class="mt-0.5 text-[11px] font-medium text-[#5aec8c]">
																		{t('paywall.pack_best_value')}
																	</div>
																</Show>
															</div>
														</div>
														<div class="shrink-0">
															<Show
																when={pendingPack() !== pack.id}
																fallback={
																	<span class="material-symbols-outlined animate-spin text-[18px] text-[#8c9aa9]">
																		progress_activity
																	</span>
																}
															>
																<span
																	dir="ltr"
																	class="inline-flex items-center gap-1 rounded-[6px] bg-[#212a33] px-2.5 py-1 font-mono text-[12.5px] font-semibold text-[#ff9953] tabular-nums"
																>
																	<span>{pack.stars_price}</span>
																	<span
																		class="material-symbols-outlined text-[13px]"
																		style={{ 'font-variation-settings': '"FILL" 1' }}
																	>
																		star
																	</span>
																</span>
															</Show>
														</div>
													</button>
												)}
											</For>

											<p class="pt-1.5 text-[11px] text-[#8c9aa9] leading-snug">
												{t('paywall.expiry_policy_banner', {
													rewardDays: wallet.rewardExpiryDays(),
													purchasedDays: wallet.purchasedExpiryDays(),
												})}
											</p>
										</div>
									</Show>

									{/* Free Credits Tab */}
									<Show when={tab() === 'free'}>
										<div class="space-y-3">
											<div class="bg-[#242e38] rounded-[8px] p-4">
												<h3 class="text-[14px] font-semibold text-white mb-1">
													{t('paywall.free_credits_title')}
												</h3>
												<p class="text-[12px] leading-snug text-[#8794a1] mb-3">
													{t('paywall.free_credits_subtitle')}
												</p>

												<div class="space-y-2 bg-[#212a33] rounded-[6px] p-3 text-[12px] text-[#cbd7e5]">
													<div class="flex items-center gap-2">
														<span class="material-symbols-outlined text-[15px] text-[#5aec8c] shrink-0">
															chat
														</span>
														<span>{t('paywall.free_credits_rule_msg')}</span>
													</div>
													<div class="flex items-center gap-2">
														<span class="material-symbols-outlined text-[15px] text-[#ff9953] shrink-0">
															rocket_launch
														</span>
														<span>{t('paywall.free_credits_rule_boost')}</span>
													</div>
													<div class="flex items-center gap-2">
														<span class="material-symbols-outlined text-[15px] text-[#4db2ff] shrink-0">
															leaderboard
														</span>
														<span>{t('paywall.free_credits_leaderboard_info')}</span>
													</div>
													<div class="flex items-center gap-2 pt-1 border-t border-white/5 text-[11px] text-[#8c9aa9]">
														<span class="material-symbols-outlined text-[14px] text-[#ff9953] shrink-0">
															schedule
														</span>
														<span>
															{t('paywall.expiry_policy_banner', {
																rewardDays: wallet.rewardExpiryDays(),
																purchasedDays: wallet.purchasedExpiryDays(),
															})}
														</span>
													</div>
												</div>

												<div class="mt-3 flex gap-2">
													<button
														type="button"
														onClick={openGroup}
														class="flex-1 flex items-center justify-center gap-1.5 rounded-[8px] frag-btn-primary py-2.5 px-3 text-[12.5px] font-semibold cursor-pointer"
													>
														<span>{t('paywall.free_credits_join_group')}</span>
													</button>
													<button
														type="button"
														onClick={goToLeaderboard}
														class="flex items-center justify-center gap-1.5 rounded-[8px] bg-[#212a33] hover:bg-[#1a2026] text-white py-2.5 px-3 text-[12.5px] font-semibold cursor-pointer"
													>
														<span>{t('paywall.free_credits_view_leaderboard')}</span>
													</button>
												</div>
											</div>
										</div>
									</Show>
								</Show>
							</Show>
						</Show>
					</div>
				</div>
			</Portal>
		</Show>
	);
};
