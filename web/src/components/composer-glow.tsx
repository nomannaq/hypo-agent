import {
    animate,
    motion,
    useMotionTemplate,
    useMotionValue,
    useReducedMotion,
} from 'motion/react';
import { useEffect } from 'react';
import type { ReactNode, Ref } from 'react';
import { cn } from '@/lib/utils';

const COLORS = '#cc8538, #a34b5f, #7653a8, #4366bc, #cc8538';

/**
 * A soft rotating gradient that brightens when the editor is focused.
 */
export function ComposerGlow({
    active,
    ref,
    children,
    className,
}: {
    active: boolean;
    ref?: Ref<HTMLDivElement>;
    children: ReactNode;
    className?: string;
}) {
    const reduce = useReducedMotion() ?? false;
    const angle = useMotionValue(0);
    const background = useMotionTemplate`conic-gradient(from ${angle}deg at 50% 50%, ${COLORS})`;

    useEffect(() => {
        if (reduce) return;
        const controls = animate(angle, angle.get() + 360, {
            duration: 14,
            ease: 'linear',
            repeat: Infinity,
        });
        return () => controls.stop();
    }, [reduce, angle]);

    return (
        <div
            ref={ref}
            className={cn(
                'group/composer relative isolate rounded-2xl',
                className,
            )}
        >
            <motion.div
                aria-hidden
                style={{ background }}
                className={cn(
                    'pointer-events-none absolute -inset-1 -z-10 rounded-2xl blur-[10px] transition-[opacity,filter] duration-300 group-has-[input:focus]/composer:opacity-60 group-has-[input:focus]/composer:blur-[14px] group-has-[textarea:focus]/composer:opacity-60 group-has-[textarea:focus]/composer:blur-[14px] motion-reduce:transition-none',
                    active ? 'opacity-36' : 'opacity-24',
                )}
            />
            {children}
        </div>
    );
}
