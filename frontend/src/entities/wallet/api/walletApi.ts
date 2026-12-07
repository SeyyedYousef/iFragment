import { apiClient } from '@/shared/api/axios.js';
import type { WalletIntelResponse } from '../model/types.js';

export const walletApi = {
	async getIntel(address: string): Promise<WalletIntelResponse> {
		const res = await apiClient.get<WalletIntelResponse>('/wallet/intel', {
			params: { address: address.trim() },
			timeout: 25_000,
		});
		return res.data;
	},
};
