import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { apiClient } from '../client';
import { REFETCH_INTERVAL_DEFAULT } from '../constants';
import { logger } from '@/lib/logger';

/**
 * 调用次数限额（渠道×模型 或 分组×渠道×模型）。
 * 与后端 model.ModelCallLimitView 对应。
 */
export interface CallLimit {
    id: number;
    scope: 'channel' | 'group';
    group_id: number;
    channel_id: number;
    model_name: string;
    daily_limit: number;
    reset_hour: number;
    reset_minute: number;
    timezone: string;
    note: string;
    created_at?: string;
    updated_at?: string;
    /** 当前窗口实时计数（列表接口填充） */
    used: number;
    remaining: number;
    window_start: number;
    window_end: number;
    next_reset_at: number;
    channel_name?: string;
    group_name?: string;
    exceeded: boolean;
    auto_disabled_at?: number;
}

export interface CallLimitUpsertRequest {
    id?: number;
    scope: 'channel' | 'group';
    group_id?: number;
    channel_id: number;
    model_name?: string;
    daily_limit: number;
    reset_hour?: number;
    reset_minute?: number;
    timezone?: string;
    note?: string;
}

const QUERY_KEY = ['call-limits', 'list'];

/** 全部限额 + 当前窗口已用/剩余/下次重置时间。 */
export function useCallLimitList() {
    return useQuery({
        queryKey: QUERY_KEY,
        queryFn: async () => apiClient.get<CallLimit[]>('/api/v1/call-limit/list'),
        refetchInterval: REFETCH_INTERVAL_DEFAULT,
    });
}

/** 创建或更新限额（同 scope+group+channel+model 视为同一行）。 */
export function useUpsertCallLimit() {
    const queryClient = useQueryClient();
    return useMutation({
        mutationFn: async (data: CallLimitUpsertRequest) =>
            apiClient.post<CallLimit>('/api/v1/call-limit/upsert', data),
        onSuccess: () => {
            queryClient.invalidateQueries({ queryKey: QUERY_KEY });
        },
        onError: (error) => {
            logger.error('调用限额保存失败:', error);
        },
    });
}

export function useDeleteCallLimit() {
    const queryClient = useQueryClient();
    return useMutation({
        mutationFn: async (id: number) => apiClient.post<null>('/api/v1/call-limit/delete', { id }),
        onSuccess: () => {
            queryClient.invalidateQueries({ queryKey: QUERY_KEY });
        },
    });
}

/** 手动清零当前窗口计数。 */
export function useResetCallLimit() {
    const queryClient = useQueryClient();
    return useMutation({
        mutationFn: async (id: number) => apiClient.post<null>('/api/v1/call-limit/reset', { id }),
        onSuccess: () => {
            queryClient.invalidateQueries({ queryKey: QUERY_KEY });
        },
    });
}
