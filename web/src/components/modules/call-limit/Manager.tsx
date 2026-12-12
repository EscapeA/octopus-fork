'use client';

import { useMemo, useState } from 'react';
import { CalendarClock, CircleAlert, Trash2 } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { Button } from '@/components/ui/button';
import {
    Dialog,
    DialogContent,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from '@/components/ui/dialog';
import {
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
} from '@/components/ui/select';
import { useChannelList } from '@/api/endpoints/channel';
import { useGroupList } from '@/api/endpoints/group';
import {
    useCallLimitList,
    useDeleteCallLimit,
    useResetCallLimit,
    useUpsertCallLimit,
    type CallLimit,
} from '@/api/endpoints/call-limit';
import { cn } from '@/lib/utils';

/**
 * 调用次数限额管理：两层限额共用一套表单。
 *   - channel：渠道 × 模型（只摘掉该模型，不禁用整个渠道）
 *   - group：分组 × 渠道 × 模型（达额自动关闭该分组项的启用开关，重置后自动恢复）
 */
export function CallLimitManager({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
    const t = useTranslations('callLimit');
    const { data: limits } = useCallLimitList();
    const { data: channels } = useChannelList();
    const { data: groups } = useGroupList();
    const upsert = useUpsertCallLimit();
    const remove = useDeleteCallLimit();
    const reset = useResetCallLimit();

    const [scope, setScope] = useState<'channel' | 'group'>('channel');
    const [groupId, setGroupId] = useState<string>('');
    const [channelId, setChannelId] = useState<string>('');
    const [modelName, setModelName] = useState<string>('');
    const [dailyLimit, setDailyLimit] = useState<string>('');
    const [resetHour, setResetHour] = useState<string>('0');
    const [resetMinute, setResetMinute] = useState<string>('0');
    const [timezone, setTimezone] = useState<string>('');
    const [note, setNote] = useState<string>('');

    // 从限额行回填表单（点已有行 = 编辑）。
    const loadIntoForm = (l: CallLimit) => {
        setScope(l.scope);
        setGroupId(String(l.group_id || ''));
        setChannelId(String(l.channel_id));
        setModelName(l.model_name);
        setDailyLimit(String(l.daily_limit));
        setResetHour(String(l.reset_hour));
        setResetMinute(String(l.reset_minute));
        setTimezone(l.timezone || '');
        setNote(l.note || '');
    };

    const channelModels = useMemo(() => {
        const ch = channels?.find((c) => c.raw.id === Number(channelId));
        if (!ch) return [];
        const raw = ch.raw.model || '';
        return raw.split(',').map((m) => m.trim()).filter(Boolean);
    }, [channels, channelId]);

    const canSubmit =
        channelId !== '' &&
        dailyLimit !== '' &&
        Number(dailyLimit) >= 0 &&
        (scope === 'channel' || groupId !== '');

    const submit = () => {
        if (!canSubmit) return;
        upsert.mutate(
            {
                scope,
                group_id: scope === 'group' ? Number(groupId) : 0,
                channel_id: Number(channelId),
                model_name: modelName.trim(),
                daily_limit: Number(dailyLimit),
                reset_hour: Number(resetHour),
                reset_minute: Number(resetMinute),
                timezone: timezone.trim(),
                note: note.trim(),
            },
            { onSuccess: () => setDailyLimit('') },
        );
    };

    const fmtReset = (ts: number) => (ts > 0 ? new Date(ts * 1000).toLocaleString() : '—');

    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent className="flex max-h-[85vh] w-[calc(100vw-1.5rem)] max-w-2xl flex-col overflow-hidden p-3 sm:p-4">
                <DialogHeader>
                    <DialogTitle className="flex items-center gap-2 text-sm sm:text-base">
                        <CalendarClock className="size-4" />
                        {t('title')}
                    </DialogTitle>
                </DialogHeader>

                {/* 表单 */}
                <div className="grid grid-cols-2 gap-1.5 text-xs sm:grid-cols-4">
                    <Select value={scope} onValueChange={(v) => setScope(v as 'channel' | 'group')}>
                        <SelectTrigger className="h-8">
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            <SelectItem value="channel">{t('scopeChannel')}</SelectItem>
                            <SelectItem value="group">{t('scopeGroup')}</SelectItem>
                        </SelectContent>
                    </Select>

                    {scope === 'group' && (
                        <Select value={groupId} onValueChange={setGroupId}>
                            <SelectTrigger className="h-8">
                                <SelectValue placeholder={t('group')} />
                            </SelectTrigger>
                            <SelectContent>
                                {(groups || []).map((g) => (
                                    <SelectItem key={g.id} value={String(g.id)}>
                                        {g.name}
                                    </SelectItem>
                                ))}
                            </SelectContent>
                        </Select>
                    )}

                    <Select value={channelId} onValueChange={(v) => { setChannelId(v); setModelName(''); }}>
                        <SelectTrigger className="h-8">
                            <SelectValue placeholder={t('channel')} />
                        </SelectTrigger>
                        <SelectContent>
                            {(channels || []).map((c) => (
                                <SelectItem key={c.raw.id} value={String(c.raw.id)}>
                                    {c.raw.name}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>

                    <Select value={modelName || '__all__'} onValueChange={(v) => setModelName(v === '__all__' ? '' : v)}>
                        <SelectTrigger className="h-8">
                            <SelectValue placeholder={t('model')} />
                        </SelectTrigger>
                        <SelectContent>
                            <SelectItem value="__all__">{t('allModels')}</SelectItem>
                            {channelModels.map((m) => (
                                <SelectItem key={m} value={m}>
                                    {m}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>

                    <input
                        className="h-8 rounded-md border border-border/40 bg-card px-2"
                        placeholder={t('dailyLimit')}
                        inputMode="numeric"
                        value={dailyLimit}
                        onChange={(e) => setDailyLimit(e.target.value.replace(/[^0-9]/g, ''))}
                    />
                    <div className="col-span-2 flex items-center gap-1">
                        <input
                            className="h-8 w-full rounded-md border border-border/40 bg-card px-2"
                            placeholder={t('resetHour')}
                            inputMode="numeric"
                            value={resetHour}
                            onChange={(e) => setResetHour(e.target.value.replace(/[^0-9]/g, '').slice(0, 2))}
                        />
                        <span className="text-muted-foreground">:</span>
                        <input
                            className="h-8 w-full rounded-md border border-border/40 bg-card px-2"
                            placeholder={t('resetMinute')}
                            inputMode="numeric"
                            value={resetMinute}
                            onChange={(e) => setResetMinute(e.target.value.replace(/[^0-9]/g, '').slice(0, 2))}
                        />
                    </div>
                    <input
                        className="h-8 rounded-md border border-border/40 bg-card px-2"
                        placeholder={t('timezonePlaceholder')}
                        value={timezone}
                        onChange={(e) => setTimezone(e.target.value)}
                    />
                    <input
                        className="col-span-2 h-8 rounded-md border border-border/40 bg-card px-2 sm:col-span-4"
                        placeholder={t('note')}
                        value={note}
                        onChange={(e) => setNote(e.target.value)}
                    />
                </div>
                <div className="flex justify-end">
                    <Button size="sm" className="h-7 px-3 text-xs" disabled={!canSubmit || upsert.isPending} onClick={submit}>
                        {t('save')}
                    </Button>
                </div>

                {/* 列表 */}
                <div className="min-h-0 flex-1 overflow-y-auto rounded-md border border-border/30">
                    {(limits || []).length === 0 ? (
                        <div className="py-8 text-center text-xs text-muted-foreground">{t('empty')}</div>
                    ) : (
                        <ul className="divide-y divide-border/25">
                            {(limits || []).map((l) => (
                                <li
                                    key={l.id}
                                    className="flex cursor-pointer flex-wrap items-center gap-x-2 gap-y-1 px-2 py-1.5 text-xs hover:bg-muted/40"
                                    onClick={() => loadIntoForm(l)}
                                >
                                    <span className={cn(
                                        'rounded-full px-1.5 py-0.5 text-[10px] font-semibold',
                                        l.scope === 'channel'
                                            ? 'bg-primary/10 text-primary'
                                            : 'bg-amber-500/10 text-amber-600',
                                    )}>
                                        {l.scope === 'channel' ? t('scopeChannel') : t('scopeGroup')}
                                    </span>
                                    {l.scope === 'group' && (
                                        <span className="truncate text-muted-foreground">{l.group_name || `#${l.group_id}`}</span>
                                    )}
                                    <span className="truncate font-medium">{l.channel_name || `#${l.channel_id}`}</span>
                                    <span className="truncate text-muted-foreground">{l.model_name || t('allModels')}</span>
                                    <span className="ml-auto tabular-nums">
                                        <span className={cn(l.exceeded ? 'text-destructive' : 'text-foreground')}>
                                            {l.used}
                                        </span>
                                        {' / '}
                                        {l.daily_limit}
                                    </span>
                                    <span className="flex w-full items-center gap-1 text-[10px] text-muted-foreground sm:w-auto">
                                        {l.exceeded && <CircleAlert className="size-3 text-destructive" />}
                                        {t('nextReset', { time: fmtReset(l.next_reset_at) })}
                                    </span>
                                    <span className="flex shrink-0 items-center gap-0.5">
                                        <Button
                                            variant="ghost"
                                            size="sm"
                                            className="h-6 px-1.5 text-[10px]"
                                            onClick={(e) => { e.stopPropagation(); reset.mutate(l.id); }}
                                        >
                                            {t('reset')}
                                        </Button>
                                        <Button
                                            variant="ghost"
                                            size="sm"
                                            className="h-6 px-1 text-destructive"
                                            onClick={(e) => { e.stopPropagation(); remove.mutate(l.id); }}
                                        >
                                            <Trash2 className="size-3" />
                                        </Button>
                                    </span>
                                </li>
                            ))}
                        </ul>
                    )}
                </div>

                <DialogFooter className="text-[10px] text-muted-foreground">
                    {t('hint')}
                </DialogFooter>
            </DialogContent>
        </Dialog>
    );
}
