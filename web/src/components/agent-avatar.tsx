import { motion, type MotionValue } from 'motion/react';
import { VoiceOrb } from '@/components/agents/voice-orb';
import { SPRING_LAYOUT } from '@/lib/ease';
import { cn } from '@/lib/utils';

// The orb's default pigment, highlight and shadow (voice-orb.tsx).
const STILL_ORB =
    'radial-gradient(circle at 35% 30%, #ffe0ac 0%, #e8754d 45%, #346b52 100%)';

/**
 * The agent's avatar beside each reply. Only the newest reply renders the
 * live WebGL orb: browsers cap live WebGL contexts (about 16), so a long chat
 * of live orbs would blank the oldest. Earlier replies get a still look-alike.
 */
export function AgentAvatar({
    live,
    activity,
    className,
}: {
    live: boolean;
    activity: MotionValue<number>;
    className?: string;
}) {
    return (
        <div aria-hidden className={cn('mt-0.5 size-7 shrink-0', className)}>
            {live ? (
                // Shares its layout ID with the welcome screen's orb, so the
                // large orb settles into the first reply.
                <motion.div layoutId="agent-orb" transition={SPRING_LAYOUT}>
                    <VoiceOrb activity={activity} className="w-7" />
                </motion.div>
            ) : (
                <div
                    className="size-7 rounded-full opacity-90"
                    style={{ background: STILL_ORB }}
                />
            )}
        </div>
    );
}
