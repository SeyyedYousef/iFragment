import { useNavigate } from '@solidjs/router';
import { createQuery } from '@tanstack/solid-query';
import { type Component, For, Show } from 'solid-js';
import { Portal } from 'solid-js/web';
import {
	getNotifications,
	markNotificationsRead,
	type UserNotificationItem,
} from '@/entities/user/index.js';
import { isRtl, t } from '@/shared/i18n/index.js';
import { haptic } from '@/shared/lib/haptic.js';

interface Props {
	open: boolean;
	onClose: () => void;
	onReadChange?: () => void;
}

export const NotificationCenterSheet: Component<Props> = (props) => {
	const navigate = useNavigate();

	const notifQuery = createQuery(() => ({
		queryKey: ['profile', 'notifications'],
		queryFn: () => getNotifications(40),
		enabled: props.open,
		staleTime: 15_000,
	}));

	const items = () => notifQuery.data?.items || [];
	const unreadCount = () => notifQuery.data?.unread_count || 0;

	const handleMarkAllRead = async () => {
		try {
			haptic.impact('light');
		} catch {}
		await markNotificationsRead(0);
		await notifQuery.refetch();
		props.onReadChange?.();
	};

	const handleOpenItem = async (item: UserNotificationItem) => {
		try {
			haptic.impact('light');
		} catch {}
		if (!item.is_read) {
			await markNotificationsRead(item.id);
			await notifQuery.refetch();
			props.onReadChange?.();
		}
		if (item.action_url && item.action_url.startsWith('/')) {
			props.onClose();
			navigate(item.action_url);
		}
	};

	const categoryIcon = (cat: string) => {
		switch (cat) {
			case 'credit_expiring':
				return { icon: 'hourglass_bottom', color: 'text-[#ff9953] bg-[#ff9953]/12' };
			case 'credit_expired':
				return { icon: 'timer_off', color: 'text-[#ff5863] bg-[#ff5863]/12' };
			case 'credit_earned':
				return { icon: 'bolt', color: 'text-[#5aec8c] bg-[#5aec8c]/12' };
			case 'season_prize':
				return { icon: 'emoji_events', color: 'text-[#ff9953] bg-[#ff9953]/15' };
			case 'season_recap':
				return { icon: 'calendar_month', color: 'text-[#4db2ff] bg-[#4db2ff]/12' };
			case 'rank_overtake':
				return { icon: 'local_fire_department', color: 'text-[#ff5863] bg-[#ff5863]/12' };
			case 'milestone':
				return { icon: 'military_tech', color: 'text-[#a78bfa] bg-[#a78bfa]/12' };
			default:
				return { icon: 'notifications', color: 'text-[#4db2ff] bg-[#4db2ff]/12' };
		}
	};

	const formatTime = (iso: string) => {
		try {
			const d = new Date(iso);
			return d.toLocaleDateString(undefined, {
				month: 'short',
				day: 'numeric',
				hour: '2-digit',
				minute: '2-digit',
			});
		} catch {
			return '';
		}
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
						aria-label={t('common.close')}
						onClick={props.onClose}
						class="absolute inset-0 bg-black/70 backdrop-blur-sm"
					/>
					<div
						class="frag-sheet absolute inset-x-0 bottom-0 mx-auto max-w-[480px] max-h-[82vh] flex flex-col rounded-t-[16px] px-4 pb-6 pt-3"
						style={{ animation: 'sheet-up 240ms cubic-bezier(0.16, 1, 0.3, 1) both' }}
					>
						<div class="mx-auto mb-3 h-1 w-9 rounded-full bg-white/15 shrink-0" />

						<div class="mb-3 flex items-center justify-between gap-2 shrink-0">
							<div class="flex items-center gap-2">
								<h2 class="text-[16px] font-semibold text-white">
									{t('settings.notifInboxTitle')}
								</h2>
								<Show when={unreadCount() > 0}>
									<span class="rounded-full bg-[#248bda] px-2 py-0.5 text-[10.5px] font-bold text-white font-mono">
										{unreadCount()}
									</span>
								</Show>
							</div>
							<div class="flex items-center gap-2">
								<Show when={unreadCount() > 0}>
									<button
										type="button"
										onClick={handleMarkAllRead}
										class="px-2.5 py-1 rounded-[6px] bg-[#242e38] hover:bg-[#293440] text-[11.5px] font-semibold text-[#4db2ff] cursor-pointer"
									>
										{t('settings.notifMarkAllRead')}
									</button>
								</Show>
								<button
									type="button"
									onClick={props.onClose}
									class="flex h-8 w-8 items-center justify-center rounded-[6px] bg-[#242e38] hover:bg-[#293440] text-[#8c9aa9] hover:text-white cursor-pointer"
								>
									<span class="material-symbols-outlined text-[18px]">close</span>
								</button>
							</div>
						</div>

						<div class="flex-1 overflow-y-auto space-y-2 pr-0.5">
							<Show
								when={!notifQuery.isLoading}
								fallback={
									<div class="space-y-2">
										<div class="h-16 rounded-[8px] bg-[#242e38] animate-pulse" />
										<div class="h-16 rounded-[8px] bg-[#242e38] animate-pulse" />
									</div>
								}
							>
								<Show
									when={items().length > 0}
									fallback={
										<div class="rounded-[10px] bg-[#242e38] p-6 text-center flex flex-col items-center gap-2">
											<span class="material-symbols-outlined text-[28px] text-[#4db2ff]">
												notifications_none
											</span>
											<p class="text-[12.5px] text-[#8c9aa9] leading-relaxed">
												{t('settings.notifEmpty')}
											</p>
										</div>
									}
								>
									<For each={items()}>
										{(item) => {
											const meta = categoryIcon(item.category);
											return (
												<button
													type="button"
													onClick={() => handleOpenItem(item)}
													class={`w-full text-start rounded-[10px] p-3 flex items-start gap-3 transition-colors cursor-pointer ${
														item.is_read
															? 'bg-[#212a33] hover:bg-[#242e38]'
															: 'bg-[#242e38] border border-[#4db2ff]/30 hover:bg-[#293440]'
													}`}
												>
													<div
														class={`w-9 h-9 rounded-[8px] flex items-center justify-center shrink-0 ${meta.color}`}
													>
														<span class="material-symbols-outlined text-[18px]">{meta.icon}</span>
													</div>
													<div class="flex-1 min-w-0">
														<div class="flex items-center justify-between gap-2">
															<span class="text-[13px] font-semibold text-white truncate">
																{item.title}
															</span>
															<Show when={!item.is_read}>
																<span class="w-2 h-2 rounded-full bg-[#4db2ff] shrink-0" />
															</Show>
														</div>
														<p class="text-[12px] text-[#9fb0c2] leading-snug mt-0.5">
															{item.body}
														</p>
														<span class="text-[10.5px] text-[#6d8394] font-mono mt-1 block">
															{formatTime(item.created_at)}
														</span>
													</div>
												</button>
											);
										}}
									</For>
								</Show>
							</Show>
						</div>
					</div>
				</div>
			</Portal>
		</Show>
	);
};
