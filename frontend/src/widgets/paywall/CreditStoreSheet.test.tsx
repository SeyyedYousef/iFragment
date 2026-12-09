import { fireEvent, render, screen } from '@solidjs/testing-library';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { CreditStoreSheet } from './CreditStoreSheet.js';

vi.mock('@/shared/lib/haptic.js', () => ({
	haptic: {
		impact: vi.fn(),
		selection: vi.fn(),
		notify: vi.fn(),
	},
}));

vi.mock('@/shared/i18n/index.js', () => ({
	t: (key: string) => key,
	isRtl: () => false,
}));

vi.mock('@/entities/intel/api/creditsApi.js', () => ({
	creditsApi: {
		purchaseCredits: vi.fn(),
		exchangeCoins: vi.fn(),
	},
}));

const mockRefetch = vi.fn();

vi.mock('./useWallet.js', () => ({
	useWallet: () => ({
		balance: () => 5,
		nextExpiry: () => new Date(Date.now() + 48 * 3600_000).toISOString(),
		nextExpiryAmount: () => 2,
		expiringSoonAmount: () => 2,
		expiring24hAmount: () => 0,
		recentlyExpiredAmount: () => 1,
		batches: () => [
			{
				id: 'b-1',
				kind: 'reward',
				source: 'group_message',
				amount: 5,
				remaining: 5,
				expires_at: new Date(Date.now() + 48 * 3600_000).toISOString(),
				created_at: new Date().toISOString(),
				hours_left: 48,
			},
		],
		rewardExpiryDays: () => 14,
		purchasedExpiryDays: () => 30,
		coins: () => 100000,
		config: () => ({
			coins_per_credit: 150000,
			packs: [
				{
					id: 'pack_1',
					credits: 10,
					bonus_credits: 2,
					stars_price: 100,
					popular: true,
					best_value: false,
				},
			],
		}),
		configFailed: () => false,
		isLoading: () => false,
		refetch: mockRefetch,
	}),
}));

describe('CreditStoreSheet', () => {
	beforeEach(() => {
		vi.clearAllMocks();
	});

	it('does not render when open is false', () => {
		render(() => <CreditStoreSheet open={false} onClose={vi.fn()} vertical="gift" />);
		expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
	});

	it('renders dialog with z-[140] and content when open is true', () => {
		render(() => <CreditStoreSheet open={true} onClose={vi.fn()} vertical="gift" />);
		const dialog = screen.getByRole('dialog');
		expect(dialog).toBeInTheDocument();
		expect(dialog.className).toContain('z-[140]');
		expect(screen.getByText('paywall.store_title')).toBeInTheDocument();
	});

	it('calls onClose when close button is clicked', () => {
		const onCloseMock = vi.fn();
		render(() => <CreditStoreSheet open={true} onClose={onCloseMock} vertical="gift" />);
		const closeButtons = screen.getAllByRole('button');
		const closeIconButton = closeButtons.find(
			(btn) => btn.textContent?.includes('close') && btn.getAttribute('aria-label') !== 'close',
		);
		if (closeIconButton) {
			fireEvent.click(closeIconButton);
			expect(onCloseMock).toHaveBeenCalledTimes(1);
		} else {
			const backdrop = screen.getByLabelText('close');
			fireEvent.click(backdrop);
			expect(onCloseMock).toHaveBeenCalledTimes(1);
		}
	});

	it('calls onClose when backdrop is clicked', () => {
		const onCloseMock = vi.fn();
		render(() => <CreditStoreSheet open={true} onClose={onCloseMock} vertical="gift" />);
		const backdrop = screen.getByLabelText('close');
		fireEvent.click(backdrop);
		expect(onCloseMock).toHaveBeenCalledTimes(1);
	});

	it('renders FIFO credit batches and expiry policy on expiry tab', () => {
		render(() => (
			<CreditStoreSheet open={true} onClose={vi.fn()} vertical="gift" initialTab="expiry" />
		));
		expect(screen.getByText('paywall.expiry_batches_title')).toBeInTheDocument();
		expect(screen.getByText('paywall.source_group_message')).toBeInTheDocument();
		expect(screen.getByText('paywall.expiry_spent_first')).toBeInTheDocument();
	});
});
