import { useNavigate } from '@solidjs/router';
import { createQuery } from '@tanstack/solid-query';
import { backButton, initData, openTelegramLink } from '@tma.js/sdk-solid';
import {
	type Component,
	createMemo,
	createSignal,
	For,
	onCleanup,
	onMount,
	Show,
} from 'solid-js';
import { type GroupLeaderboardEntry, getGroupLeaderboard } from '@/entities/user/index.js';
import { buildAvatarUrl } from '@/shared/api/config.js';
import { isRtl, t } from '@/shared/i18n/index.js';
import { haptic } from '@/shared/lib/haptic.js';
import { TonIcon } from '@/shared/ui/fragment/FragmentPrimitives.js';
import { BottomNav } from '@/widgets/bottom-nav/index.js';

function getCurrentUTCMonthKey(): string {
	const now = new Date();
	const y = now.getUTCFullYear();
	const m = String(now.getUTCMonth() + 1).padStart(2, '0');
	return `${y}-${m}`;
}

function getPrevUTCMonthKey(monthKey: string): string {
	const [yStr, mStr] = monthKey.split('-');
	const y = Number(yStr);
	const m = Number(mStr);
	if (!y || !m) return getCurrentUTCMonthKey();
	const d = new Date(Date.UTC(y, m - 2, 1));
	return `${d.getUTCFullYear()}-${String(d.getUTCMonth() + 1).padStart(2, '0')}`;
}

export const LeaderboardPage: Component = () => {
	const navigate = useNavigate();
	const currentUTCMonth = getCurrentUTCMonthKey();
	const [activeTab, setActiveTab] = createSignal<'messages' | 'boosts'>('messages');
	const [selectedMonth, setSelectedMonth] = createSignal<string>(currentUTCMonth);
	const [selectedUser, setSelectedUser] = createSignal<GroupLeaderboardEntry | null>(null);
	const [highlightedUserId, setHighlightedUserId] = createSignal<number | null>(null);
	const [nowMs, setNowMs] = createSignal<number>(Date.now());

	const currentUser = () => initData.user() as any;

	const leaderboardQuery = createQuery(() => ({
		queryKey: ['leaderboard', 'group', activeTab(), selectedMonth(), currentUser()?.id],
		queryFn: () => getGroupLeaderboard(activeTab(), currentUser()?.id, selectedMonth()),
		staleTime: 30000,
		refetchInterval: 120000,
	}));

	const data = () => leaderboardQuery.data;
	const top3 = () => data()?.top3 || [];
	const featured = () => data()?.featured || [];
	const items = () => data()?.items || [];
	const allRanked = () => [...top3(), ...featured(), ...items()];
	const myStats = () => data()?.my_stats;

	const availableMonthKeys = createMemo(() => {
		const fromApi = (data()?.available_months || []).map((s) => s.month_key).filter(Boolean);
		const set = new Set<string>([currentUTCMonth, getPrevUTCMonthKey(currentUTCMonth), ...fromApi]);
		return Array.from(set).sort((a, b) => b.localeCompare(a));
	});

	const formatMonthLabel = (monthKey: string): string => {
		if (monthKey === 'all') return t('leaderboard.allTimeTab');
		const parts = monthKey.split('-');
		if (parts.length !== 2) return monthKey;
		const [year, mm] = parts;
		const monthName = t(`leaderboard.month_${mm}` as any) || mm;
		return `${monthName} ${year}`;
	};

	const resetCountdownText = createMemo(() => {
		const targetIso = data()?.resets_at;
		if (!targetIso) return '';
		const diff = new Date(targetIso).getTime() - nowMs();
		if (Number.isNaN(diff) || diff <= 0) return '0h';
		const totalMin = Math.floor(diff / 60_000);
		const days = Math.floor(totalMin / 1440);
		const hours = Math.floor((totalMin % 1440) / 60);
		const mins = totalMin % 60;
		if (days > 0) return `${days}d ${hours}h`;
		return `${hours}h ${mins}m`;
	});

	const myResolvedRank = () => {
		const uid = currentUser()?.id;
		if (uid) {
			const idx = allRanked().findIndex((e) => Number(e.user_id) === Number(uid));
			if (idx !== -1) return allRanked()[idx].rank || idx + 1;
		}
		return myStats()?.rank || 0;
	};

	onMount(() => {
		const timer = setInterval(() => setNowMs(Date.now()), 60_000);
		onCleanup(() => clearInterval(timer));

		try {
			backButton.show();
			const off = backButton.onClick(() => {
				try {
					haptic.impact('light');
				} catch {}
				navigate('/');
			});
			onCleanup(() => {
				off();
				try {
					backButton.hide();
				} catch {}
			});
		} catch {}
	});

	const formatScore = (val: number): string => {
		if (val >= 1_000_000) return `${(val / 1_000_000).toFixed(1).replace(/\.0$/, '')}M`;
		if (val >= 1_000) return `${(val / 1_000).toFixed(1).replace(/\.0$/, '')}K`;
		return (val || 0).toLocaleString('en-US');
	};

	const handleOpenGroup = () => {
		try {
			haptic.impact('medium');
			openTelegramLink('https://t.me/FragmentInvestors');
		} catch {
			window.open('https://t.me/FragmentInvestors', '_blank');
		}
	};

	const handleBoostGroup = () => {
		try {
			haptic.impact('medium');
			openTelegramLink('https://t.me/boost/FragmentInvestors');
		} catch {
			window.open('https://t.me/boost/FragmentInvestors', '_blank');
		}
	};

	const resolveAvatarUrl = (entry?: {
		photo_url?: string | null;
		username?: string | null;
		user_id?: number | null;
	}) => {
		if (!entry) return '';
		const p = entry.photo_url?.trim();
		if (p) return buildAvatarUrl(p);
		if (entry.user_id) return buildAvatarUrl(`/api/v1/profile/avatar/${entry.user_id}`);
		const u = entry.username?.replace('@', '').trim();
		if (u) return `https://t.me/i/userpic/320/${u}.jpg`;
		return '';
	};

	const handleAvatarError = (
		e: Event & { currentTarget: HTMLImageElement },
		entry?: { user_id?: number | null; username?: string | null },
	) => {
		if (!entry) {
			e.currentTarget.style.display = 'none';
			return;
		}
		const current = e.currentTarget.src;
		const avatarApi = entry.user_id
			? buildAvatarUrl(`/api/v1/profile/avatar/${entry.user_id}`)
			: '';
		const u = entry.username?.replace('@', '').trim();
		const telegramCdn = u ? `https://t.me/i/userpic/320/${u}.jpg` : '';

		if (avatarApi && !current.includes(`/profile/avatar/${entry.user_id}`)) {
			e.currentTarget.src = avatarApi;
		} else if (telegramCdn && !current.includes(`/userpic/320/${u}.jpg`)) {
			e.currentTarget.src = telegramCdn;
		} else {
			e.currentTarget.style.display = 'none';
		}
	};

	const handleJumpToMyRank = () => {
		const uid = currentUser()?.id || myStats()?.user_id;
		if (!uid) return;
		try {
			haptic.impact('light');
			const el = document.getElementById(`leaderboard-row-${uid}`);
			if (el) {
				el.scrollIntoView({ behavior: 'smooth', block: 'center' });
				setHighlightedUserId(Number(uid));
				setTimeout(() => setHighlightedUserId(null), 2500);
			}
		} catch {}
	};

	const selectMonth = (m: string) => {
		try {
			haptic.selection();
		} catch {}
		setSelectedMonth(m);
	};

	const seasonStatus = () => data()?.season_status || (selectedMonth() === 'all' ? 'all_time' : selectedMonth() === currentUTCMonth ? 'active' : 'finalized');

	return (
		<div
			class="frag-canvas min-h-screen text-white font-frag-sans flex flex-col relative overflow-x-clip pb-36"
			dir={isRtl() ? 'rtl' : 'ltr'}
		>
			{/* Authentic Fragment.com Sticky Top Header */}
			<header class="frag-header sticky top-0 z-40 w-full h-[52px] px-4 flex items-center justify-between gap-3">
				<button
					type="button"
					onClick={() => navigate('/')}
					class="flex items-center gap-2 text-white hover:opacity-90 transition-opacity shrink-0 cursor-pointer"
				>
					<TonIcon size={20} color="#4db2ff" />
					<span class="text-[15px] font-bold tracking-[0.04em]" dir="ltr">
						FRAGMENT
					</span>
				</button>

				<button
					type="button"
					onClick={activeTab() === 'boosts' ? handleBoostGroup : handleOpenGroup}
					class="h-8 px-3 rounded-[6px] frag-btn-primary text-[12px] font-semibold flex items-center gap-1.5 cursor-pointer"
				>
					<span>
						{activeTab() === 'boosts' ? t('leaderboard.boostGroupCta') : '@FragmentInvestors'}
					</span>
					<span class="material-symbols-outlined text-[14px]">north_east</span>
				</button>
			</header>

			<div class="w-full max-w-[520px] mx-auto px-4 pt-5 relative z-10 flex flex-col gap-4">
				{/* Title & My Rank Strip */}
				<div class="flex items-center justify-between gap-3 flex-wrap">
					<div>
						<div class="flex items-center gap-2 flex-wrap">
							<h1 class="text-[20px] sm:text-[22px] font-bold tracking-[-0.015em] text-white">
								{t('leaderboard.title')}
							</h1>
							<span class="px-2 py-0.5 rounded-[4px] bg-[#ff9953]/10 text-[#ff9953] text-[11px] font-semibold">
								{t('leaderboard.top100')}
							</span>
						</div>
						<p class="text-[12.5px] text-[#8794a1] mt-0.5">
							{activeTab() === 'messages'
								? t('leaderboard.subtitleMessages')
								: t('leaderboard.subtitleBoosts')}
						</p>
					</div>

					<Show when={myResolvedRank() > 0}>
						<button
							type="button"
							onClick={handleJumpToMyRank}
							class="px-3 py-1.5 rounded-[8px] bg-[#212a33] hover:bg-[#293440] text-[12px] font-semibold text-[#4db2ff] flex items-center gap-1.5 cursor-pointer"
						>
							<span>{t('leaderboard.yourRankShort', { rank: myResolvedRank() })}</span>
						</button>
					</Show>
				</div>

				{/* Monthly Season Banner + Live Reset Countdown */}
				<div class="frag-card p-3.5 flex flex-col gap-2.5 border border-white/5">
					<div class="flex items-center justify-between gap-2 flex-wrap">
						<div class="flex items-center gap-2 min-w-0">
							<span class="text-[15px] font-bold text-white truncate">
								{formatMonthLabel(selectedMonth())}
							</span>
							<span
								class={`px-2 py-0.5 rounded-[4px] text-[10px] font-bold tracking-wide uppercase ${
									seasonStatus() === 'active'
										? 'bg-[#5aec8c]/15 text-[#5aec8c]'
										: seasonStatus() === 'finalized'
											? 'bg-[#ff9953]/15 text-[#ff9953]'
											: 'bg-[#4db2ff]/15 text-[#4db2ff]'
								}`}
							>
								{seasonStatus() === 'active'
									? t('leaderboard.seasonLive')
									: seasonStatus() === 'finalized'
										? t('leaderboard.seasonArchived')
										: t('leaderboard.seasonAllTime')}
							</span>
						</div>

						<Show when={seasonStatus() === 'active' && resetCountdownText()}>
							<span class="inline-flex items-center gap-1 px-2 py-0.5 rounded-[4px] bg-[#242e38] text-[#cbd7e5] font-mono text-[11px] font-semibold tabular-nums">
								<span class="material-symbols-outlined text-[13px] text-[#4db2ff]">schedule</span>
								<span>{t('leaderboard.resetsIn', { time: resetCountdownText() })}</span>
							</span>
						</Show>
					</div>

					{/* Stats + Next Rank Gap Row */}
					<div class="flex items-center justify-between gap-3 text-[11.5px] text-[#8c9aa9] flex-wrap">
						<div class="flex items-center gap-3 font-mono tabular-nums">
							<span>
								{t('leaderboard.participants')}:{' '}
								<strong class="text-white">{formatScore(data()?.total_participants || 0)}</strong>
							</span>
							<span>
								{t('leaderboard.totalActivity')}:{' '}
								<strong class="text-white">{formatScore(data()?.total_score || 0)}</strong>
							</span>
						</div>

						<Show when={(myStats()?.podium_medals || 0) > 0}>
							<span class="inline-flex items-center gap-1 text-[#ff9953] font-semibold">
								<span class="material-symbols-outlined text-[14px]">emoji_events</span>
								<span>{t('leaderboard.podiumMedals', { count: myStats()!.podium_medals! })}</span>
							</span>
						</Show>
					</div>

					<Show when={myResolvedRank() > 1 && (myStats()?.next_rank_gap || 0) > 0}>
						<div class="rounded-[6px] bg-[#4db2ff]/10 px-2.5 py-1.5 text-[11.5px] font-medium text-[#7cc9ff] flex items-center gap-1.5">
							<span class="material-symbols-outlined text-[15px]">trending_up</span>
							<span>
								{t('leaderboard.nextRankGap', {
									gap: myStats()!.next_rank_gap!,
									rank: myResolvedRank() - 1,
								})}
							</span>
						</div>
					</Show>

					<Show when={seasonStatus() === 'active'}>
						<p class="text-[11px] text-[#788897] leading-snug">
							{t('leaderboard.monthlyPrizesHint')}
						</p>
					</Show>
				</div>

				{/* Monthly Archive Switcher Strip (Current Month, Previous Month, All Older Months, All-Time) */}
				<div class="flex flex-col gap-1.5">
					<span class="text-[11px] font-semibold text-[#8c9aa9] px-0.5">
						{t('leaderboard.monthArchivesLabel')}
					</span>
					<div class="flex items-center gap-1.5 overflow-x-auto pb-1 no-scrollbar">
						<For each={availableMonthKeys()}>
							{(mKey, idx) => {
								const active = () => selectedMonth() === mKey;
								const label = () =>
									mKey === currentUTCMonth
										? `${t('leaderboard.currentMonth')} (${mKey})`
										: idx() === 1 && mKey === getPrevUTCMonthKey(currentUTCMonth)
											? `${t('leaderboard.previousMonth')} (${mKey})`
											: formatMonthLabel(mKey);
								return (
									<button
										type="button"
										onClick={() => selectMonth(mKey)}
										class={`shrink-0 px-3 py-1.5 rounded-[7px] text-[12px] font-semibold transition-colors cursor-pointer flex items-center gap-1.5 ${
											active()
												? 'bg-[#248bda] text-white'
												: 'bg-[#212a33] text-[#8c9aa9] hover:text-white hover:bg-[#293440]'
										}`}
									>
										<Show when={mKey === currentUTCMonth}>
											<span class="w-1.5 h-1.5 rounded-full bg-[#5aec8c]" />
										</Show>
										<span>{label()}</span>
									</button>
								);
							}}
						</For>
						<button
							type="button"
							onClick={() => selectMonth('all')}
							class={`shrink-0 px-3 py-1.5 rounded-[7px] text-[12px] font-semibold transition-colors cursor-pointer flex items-center gap-1 ${
								selectedMonth() === 'all'
									? 'bg-[#248bda] text-white'
									: 'bg-[#212a33] text-[#8c9aa9] hover:text-white hover:bg-[#293440]'
							}`}
						>
							<span class="material-symbols-outlined text-[14px] text-[#ff9953]">workspace_premium</span>
							<span>{t('leaderboard.allTimeTab')}</span>
						</button>
					</div>
				</div>

				{/* 2-Tab Fragment Horizontal Bar (Messages | Boosts) */}
				<div class="flex items-center border-b border-[#293440] gap-6 px-1">
					<button
						type="button"
						onClick={() => {
							try {
								haptic.selection();
							} catch {}
							setActiveTab('messages');
						}}
						class={`relative pb-2.5 text-[13.5px] font-semibold flex items-center gap-1.5 transition-colors cursor-pointer ${
							activeTab() === 'messages' ? 'text-white' : 'text-[#8c9aa9] hover:text-white'
						}`}
					>
						<span class="material-symbols-outlined text-[16px]">chat_bubble</span>
						<span>{t('leaderboard.tabMessages')}</span>
						<Show when={activeTab() === 'messages'}>
							<span class="absolute inset-x-0 bottom-0 h-[3px] bg-[#248bda] rounded-t-[3px]" />
						</Show>
					</button>

					<button
						type="button"
						onClick={() => {
							try {
								haptic.selection();
							} catch {}
							setActiveTab('boosts');
						}}
						class={`relative pb-2.5 text-[13.5px] font-semibold flex items-center gap-1.5 transition-colors cursor-pointer ${
							activeTab() === 'boosts' ? 'text-white' : 'text-[#8c9aa9] hover:text-white'
						}`}
					>
						<span class="material-symbols-outlined text-[16px]">rocket_launch</span>
						<span>{t('leaderboard.tabBoosts')}</span>
						<Show when={activeTab() === 'boosts'}>
							<span class="absolute inset-x-0 bottom-0 h-[3px] bg-[#248bda] rounded-t-[3px]" />
						</Show>
					</button>
				</div>

				{/* Loading / Error / Podium + Table */}
				<Show
					when={!leaderboardQuery.isLoading && !leaderboardQuery.isError}
					fallback={
						<Show
							when={!leaderboardQuery.isError}
							fallback={
								<div class="frag-card p-6 text-center flex flex-col items-center gap-3">
									<span class="material-symbols-outlined text-[#ff5863] text-[28px]">
										error_outline
									</span>
									<span class="text-[#8794a1] text-[13px]">{t('leaderboard.loadError')}</span>
									<button
										type="button"
										onClick={() => leaderboardQuery.refetch()}
										class="frag-btn-secondary h-9 px-4 text-[12.5px] font-semibold"
									>
										{t('leaderboard.retry')}
									</button>
								</div>
							}
						>
							<div class="space-y-2">
								<div class="h-14 rounded-[8px] bg-[#212a33] animate-pulse" />
								<div class="h-14 rounded-[8px] bg-[#212a33] animate-pulse" />
								<div class="h-14 rounded-[8px] bg-[#212a33] animate-pulse" />
							</div>
						</Show>
					}
				>
					<Show
						when={allRanked().length > 0}
						fallback={
							<div class="frag-card p-8 text-center flex flex-col items-center gap-2.5">
								<span class="material-symbols-outlined text-[28px] text-[#4db2ff]">
									{activeTab() === 'messages' ? 'chat_bubble' : 'rocket_launch'}
								</span>
								<p class="text-[13px] text-[#8794a1]">
									{seasonStatus() === 'finalized'
										? t('leaderboard.archiveEmpty')
										: t('leaderboard.emptyState')}
								</p>
							</div>
						}
					>
						{/* Top 3 Podium Cards */}
						<Show when={top3().length > 0}>
							<div class="grid grid-cols-3 gap-2 items-end pt-1">
								<For each={[top3()[1], top3()[0], top3()[2]].filter(Boolean) as GroupLeaderboardEntry[]}>
									{(entry) => {
										const isFirst = () => entry.rank === 1;
										const isSecond = () => entry.rank === 2;
										return (
											<button
												type="button"
												onClick={() => setSelectedUser(entry)}
												class={`frag-card p-2.5 flex flex-col items-center text-center gap-1.5 cursor-pointer transition-transform active:scale-[0.98] border ${
													isFirst()
														? 'border-[#ff9953]/50 bg-[#242e38] -translate-y-1.5'
														: isSecond()
															? 'border-[#a5b8cc]/30 bg-[#1f2832]'
															: 'border-[#cd7f32]/30 bg-[#1f2832]'
												}`}
											>
												<span
													class={`text-[11px] font-mono font-bold px-2 py-0.5 rounded-full ${
														isFirst()
															? 'bg-[#ff9953]/20 text-[#ff9953]'
															: isSecond()
																? 'bg-[#a5b8cc]/15 text-[#c5d4e3]'
																: 'bg-[#cd7f32]/20 text-[#e09b5d]'
													}`}
												>
													#{entry.rank}
												</span>
												<div
													class={`rounded-full bg-[#293440] overflow-hidden flex items-center justify-center font-bold text-[#4db2ff] ${
														isFirst() ? 'w-12 h-12 text-[16px]' : 'w-10 h-10 text-[13px]'
													}`}
												>
													<Show
														when={resolveAvatarUrl(entry)}
														fallback={
															<span>
																{(entry.first_name || entry.username || 'U')[0]?.toUpperCase()}
															</span>
														}
													>
														<img
															src={resolveAvatarUrl(entry)}
															alt={entry.first_name || t('fragUi.member')}
															class="w-full h-full object-cover"
															loading="lazy"
															referrerPolicy="no-referrer"
															onError={(e) => handleAvatarError(e, entry)}
														/>
													</Show>
												</div>
												<span class="text-[12px] font-semibold text-white truncate max-w-full">
													{entry.first_name || entry.username || t('fragUi.member')}
												</span>
												<span class="font-mono text-[13px] font-bold text-[#5aec8c] tabular-nums">
													{formatScore(entry.score || 0)}
												</span>
												<Show when={isFirst() && seasonStatus() === 'finalized'}>
													<span class="text-[9.5px] font-bold uppercase tracking-wider text-[#ff9953]">
														{t('leaderboard.championBadge')}
													</span>
												</Show>
											</button>
										);
									}}
								</For>
							</div>
						</Show>

						{/* Authentic Fragment.com Data Table */}
						<div class="frag-table-container">
							<div class="frag-table-header grid grid-cols-12 px-3.5 py-2">
								<span class="col-span-2">{t('fragUi.rank')}</span>
								<span class="col-span-7">{t('fragUi.member')}</span>
								<span class="col-span-3 text-end">
									{activeTab() === 'messages'
										? t('leaderboard.tabMessages')
										: t('leaderboard.tabBoosts')}
								</span>
							</div>

							<For each={allRanked()}>
								{(entry, idx) => {
									const rank = () => entry.rank || idx() + 1;
									const isMe = () =>
										Boolean(
											currentUser()?.id && Number(entry.user_id) === Number(currentUser()?.id),
										);
									const isHighlighted = () => Number(entry.user_id) === highlightedUserId();
									const score = () => entry.score || 0;

									return (
										<button
											type="button"
											id={`leaderboard-row-${entry.user_id}`}
											onClick={() => setSelectedUser(entry)}
											class={`frag-table-row w-full grid grid-cols-12 items-center px-3.5 py-2.5 text-start cursor-pointer ${
												isMe() || isHighlighted() ? 'bg-[#293440]' : ''
											}`}
										>
											<div class="col-span-2 flex items-center">
												<span
													class={`font-mono text-[13px] font-semibold px-1.5 py-0.5 rounded-[4px] ${
														rank() === 1
															? 'bg-[#ff9953]/15 text-[#ff9953]'
															: rank() === 2
																? 'bg-[#a5b8cc]/15 text-[#a5b8cc]'
																: rank() === 3
																	? 'bg-[#ff9953]/10 text-[#ff9953]'
																	: 'text-[#8c9aa9]'
													}`}
												>
													#{rank()}
												</span>
											</div>

											<div class="col-span-7 flex items-center gap-2.5 min-w-0 pr-2">
												<div class="w-8 h-8 rounded-full bg-[#242e38] overflow-hidden flex items-center justify-center shrink-0 text-[12px] font-semibold text-[#4db2ff]">
													<Show
														when={resolveAvatarUrl(entry)}
														fallback={
															<span>
																{(entry.first_name || entry.username || 'U')[0]?.toUpperCase()}
															</span>
														}
													>
														<img
															src={resolveAvatarUrl(entry)}
															alt={entry.first_name || t('fragUi.member')}
															class="w-full h-full object-cover"
															loading="lazy"
															referrerPolicy="no-referrer"
															onError={(e) => handleAvatarError(e, entry)}
														/>
													</Show>
												</div>
												<div class="flex flex-col min-w-0">
													<div class="flex items-center gap-1.5">
														<span class="text-[13.5px] font-semibold text-white truncate">
															{entry.first_name || entry.username || t('fragUi.member')}
														</span>
														<Show when={isMe()}>
															<span class="px-1.5 py-0.2 rounded-[4px] bg-[#4db2ff]/10 text-[#4db2ff] text-[10px] font-semibold">
																{t('fragUi.you')}
															</span>
														</Show>
													</div>
													<Show when={entry.username}>
														<span class="text-[11.5px] text-[#4db2ff] font-mono truncate" dir="ltr">
															@{entry.username?.replace(/^@/, '')}
														</span>
													</Show>
												</div>
											</div>

											<div class="col-span-3 text-end flex flex-col items-end">
												<span class="font-mono text-[13.5px] font-semibold text-white tabular-nums">
													{formatScore(score())}
												</span>
												<Show when={(entry.credits_earned || 0) > 0 && selectedMonth() !== 'all'}>
													<span class="text-[10px] font-mono text-[#5aec8c] tabular-nums">
														{t('leaderboard.creditsEarnedMonth', {
															credits: entry.credits_earned!,
														})}
													</span>
												</Show>
											</div>
										</button>
									);
								}}
							</For>
						</div>
					</Show>
				</Show>
			</div>

			{/* Member Profile Quick Modal */}
			<Show when={selectedUser()}>
				{(u) => (
					<div
						class="fixed inset-0 z-50 bg-black/70 backdrop-blur-sm flex items-center justify-center p-4"
						onClick={() => setSelectedUser(null)}
					>
						<div
							class="bg-[#212a33] w-full max-w-sm rounded-[12px] p-5 flex flex-col items-center text-center gap-3"
							onClick={(e) => e.stopPropagation()}
						>
							<div class="w-16 h-16 rounded-full bg-[#242e38] overflow-hidden flex items-center justify-center text-[20px] font-bold text-[#4db2ff]">
								<Show
									when={resolveAvatarUrl(u())}
									fallback={
										<span>{(u().first_name || u().username || 'U')[0]?.toUpperCase()}</span>
									}
								>
									<img
										src={resolveAvatarUrl(u())}
										alt={u().first_name || t('fragUi.member')}
										class="w-full h-full object-cover"
										onError={(e) => handleAvatarError(e, u())}
									/>
								</Show>
							</div>
							<div>
								<h3 class="text-[17px] font-bold text-white">
									{u().first_name || u().username || t('fragUi.member')}
								</h3>
								<Show when={u().username}>
									<p class="text-[13px] text-[#4db2ff] font-mono mt-0.5" dir="ltr">
										@{u().username?.replace(/^@/, '')}
									</p>
								</Show>
							</div>
							<div class="w-full bg-[#242e38] rounded-[8px] p-3 grid grid-cols-2 gap-2 text-center">
								<div>
									<span class="text-[11px] text-[#8c9aa9] block">{t('fragUi.rank')}</span>
									<span class="text-[15px] font-bold text-white font-mono">
										#{u().rank || '—'}
									</span>
								</div>
								<div>
									<span class="text-[11px] text-[#8c9aa9] block">
										{activeTab() === 'messages'
											? t('leaderboard.tabMessages')
											: t('leaderboard.tabBoosts')}
									</span>
									<span class="text-[15px] font-bold text-[#5aec8c] font-mono">
										{formatScore(u().score || 0)}
									</span>
								</div>
							</div>
							<button
								type="button"
								onClick={() => setSelectedUser(null)}
								class="frag-btn-primary w-full h-10 rounded-[8px] text-[13px] font-semibold cursor-pointer"
							>
								{t('common.close')}
							</button>
						</div>
					</div>
				)}
			</Show>

			<BottomNav />
		</div>
	);
};
