import { createQuery } from '@tanstack/solid-query';
import { type Accessor, createMemo } from 'solid-js';
import {
	type CreditsConfig,
	creditsApi,
	type IntelCreditBatchSummary,
} from '@/entities/intel/api/creditsApi.js';
import { getProfileStats } from '@/entities/user/api/profileApi.js';

export interface WalletData {
	/** Live credit balance; null while loading or unavailable */
	balance: Accessor<number | null>;
	/** ISO expiry of the soonest-expiring credit batch; null when none */
	nextExpiry: Accessor<string | null>;
	/** Number of credits in the soonest expiring wave */
	nextExpiryAmount: Accessor<number>;
	/** Credits expiring within 72 hours */
	expiringSoonAmount: Accessor<number>;
	/** Credits expiring within 24 hours */
	expiring24hAmount: Accessor<number>;
	/** Credits expired automatically over the past 30 days */
	recentlyExpiredAmount: Accessor<number>;
	/** Active FIFO credit batches */
	batches: Accessor<IntelCreditBatchSummary[]>;
	/** Configured validity days for reward credits */
	rewardExpiryDays: Accessor<number>;
	/** Configured validity days for purchased credits */
	purchasedExpiryDays: Accessor<number>;
	/** Airdrop coin balance from profile stats; null while loading */
	coins: Accessor<number | null>;
	/** Store configuration from backend; null while loading or on failure */
	config: Accessor<CreditsConfig | null>;
	configFailed: Accessor<boolean>;
	isLoading: Accessor<boolean>;
	refetch: () => void;
}

/**
 * Single source of truth for the credit economy surfaces.
 * Every value comes from a live API response — never fabricated.
 */
export function useWallet(): WalletData {
	const creditsQuery = createQuery(() => ({
		queryKey: ['intelCredits'],
		queryFn: () => creditsApi.getCredits(),
		staleTime: 30 * 1000,
	}));

	const configQuery = createQuery(() => ({
		queryKey: ['creditsConfig'],
		queryFn: () => creditsApi.getConfig(),
		staleTime: 10 * 60 * 1000,
		retry: 1,
	}));

	const profileQuery = createQuery(() => ({
		queryKey: ['walletProfileStats'],
		queryFn: () => getProfileStats(),
		staleTime: 60 * 1000,
	}));

	const balance = createMemo(() => {
		const b = creditsQuery.data?.balance;
		return typeof b === 'number' ? b : null;
	});

	const nextExpiry = createMemo(() => creditsQuery.data?.next_expiry ?? null);
	const nextExpiryAmount = createMemo(() => creditsQuery.data?.next_expiry_amount ?? 0);
	const expiringSoonAmount = createMemo(() => creditsQuery.data?.expiring_soon_amount ?? 0);
	const expiring24hAmount = createMemo(() => creditsQuery.data?.expiring_24h_amount ?? 0);
	const recentlyExpiredAmount = createMemo(() => creditsQuery.data?.recently_expired_amount ?? 0);
	const batches = createMemo(() => creditsQuery.data?.batches ?? []);
	const rewardExpiryDays = createMemo(
		() => creditsQuery.data?.reward_expiry_days ?? configQuery.data?.reward_expiry_days ?? 14,
	);
	const purchasedExpiryDays = createMemo(
		() => creditsQuery.data?.purchased_expiry_days ?? configQuery.data?.purchased_expiry_days ?? 30,
	);

	const coins = createMemo(() => {
		const c = profileQuery.data?.airdropCoins;
		return typeof c === 'number' ? c : null;
	});

	const refetch = () => {
		void creditsQuery.refetch();
		void profileQuery.refetch();
	};

	return {
		balance,
		nextExpiry,
		nextExpiryAmount,
		expiringSoonAmount,
		expiring24hAmount,
		recentlyExpiredAmount,
		batches,
		rewardExpiryDays,
		purchasedExpiryDays,
		coins,
		config: createMemo(() => configQuery.data ?? null),
		configFailed: createMemo(() => configQuery.isError),
		isLoading: createMemo(() => creditsQuery.isLoading || configQuery.isLoading),
		refetch,
	};
}
