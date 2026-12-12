'use client';

import { useState } from 'react';
import { CalendarClock } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { Button } from '@/components/ui/button';
import { CallLimitManager } from './Manager';

/** 分组页工具栏入口：打开调用次数限额管理弹窗。 */
export function CallLimitButton({ className }: { className?: string }) {
    const t = useTranslations('callLimit');
    const [open, setOpen] = useState(false);
    return (
        <>
            <Button variant="outline" className={className} onClick={() => setOpen(true)}>
                <CalendarClock className="size-4" />
                {t('button')}
            </Button>
            <CallLimitManager open={open} onOpenChange={setOpen} />
        </>
    );
}
