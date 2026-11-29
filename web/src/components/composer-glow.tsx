import {
    animate,
    AnimatePresence,
    motion,
    useMotionTemplate,
    useMotionValue,
    useReducedMotion,
} from 'motion/react';
import { useEffect } from 'react';
import type { ReactNode } from 'react';
import { cn } from '@/lib/utils';

const COLORS = '#ff7a1a, #ff2d55, #a23cff, #3b6bff, #ff2d55, #ff7a1a';

/**
 * A rotating gradient glow behind the composer that appears only while the
 * agent works, so color means "busy". The children stay mounted throughout,
 * keeping the draft and focus when a run starts or ends.
 */
export function ComposerGlow({
    active,
    children,
    className,
}: {
    active: boolean;
    children: ReactNode;
    className?: string;
}) {
    const reduce = useReducedMotion() ?? false;
    const angle = useMotionValue(0);
    const background = useMotionTemplate`conic-gradient(from ${angle}deg at 50% 50%, ${COLORS})`;

    useEffect(() => {
        if (!active || reduce) return;
        const controls = animate(angle, angle.get() + 360, {
            duration: 4,
            ease: 'linear',
            repeat: Infinity,
        });
        return () => controls.stop();
    }, [active, reduce, angle]);

    return (
        <div className={cn('relative isolate rounded-2xl', className)}>
            <AnimatePresence>
                {active && (
                    <motion.div
                        aria-hidden
                        style={{ background }}
                        initial={{ opacity: 0 }}
                        animate={{ opacity: 0.5 }}
                        exit={{ opacity: 0 }}
                        transition={{ duration: 0.6 }}
                        className="pointer-events-none absolute -inset-x-16 -inset-y-10 -z-10 rounded-[3rem] blur-3xl"
                    />
                )}
            </AnimatePresence>
            {children}
        </div>
    );
}
