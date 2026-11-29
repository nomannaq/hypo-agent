import { Link } from '@inertiajs/react';
import type { PropsWithChildren } from 'react';
import { useCurrentUrl } from '@/hooks/use-current-url';
import { cn } from '@/lib/utils';
import { edit as editAppearance } from '@/routes/appearance';
import { edit } from '@/routes/profile';
import { edit as editMemory } from '@/routes/memory';
import { edit as editSecurity } from '@/routes/security';

const sidebarNavItems = [
    { title: 'Profile', href: edit() },
    { title: 'Security', href: editSecurity() },
    { title: 'Appearance', href: editAppearance() },
    { title: 'Memory', href: editMemory() },
];

export default function SettingsLayout({ children }: PropsWithChildren) {
    const { isCurrentOrParentUrl } = useCurrentUrl();

    return (
        <div className="@container mx-auto w-full max-w-5xl px-4 py-5 sm:px-8 sm:py-8">
            <h1 className="mb-6 text-2xl font-semibold tracking-tight">
                Settings
            </h1>
            <div className="grid gap-6 @min-[44rem]:grid-cols-[10rem_minmax(0,1fr)] @min-[44rem]:gap-10">
                <nav
                    className="flex flex-wrap gap-1 border-b border-border/60 pb-3 @min-[44rem]:flex-col @min-[44rem]:border-b-0 @min-[44rem]:pb-0"
                    aria-label="Settings"
                >
                    {sidebarNavItems.map(({ title, href }) => {
                        const active = isCurrentOrParentUrl(href);
                        return (
                            <Link
                                key={title}
                                href={href}
                                aria-current={active ? 'page' : undefined}
                                className={cn(
                                    'rounded-md px-3 py-2 text-sm text-muted-foreground outline-none hover:bg-muted/60 hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring',
                                    active &&
                                        'bg-muted/70 font-medium text-foreground',
                                )}
                            >
                                {title}
                            </Link>
                        );
                    })}
                </nav>
                <section className="max-w-2xl min-w-0 space-y-10">
                    {children}
                </section>
            </div>
        </div>
    );
}
