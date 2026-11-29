import { router, usePage } from '@inertiajs/react';
import { CalendarClock, LogOut, PanelLeft, Plus, Settings } from 'lucide-react';
import type { ReactNode } from 'react';
import { ChatApp } from '@/components/agents/chat-app';
import AppLogo from '@/components/app-logo';
import ChatActions from '@/components/chat-actions';
import {
    AnimatedSidebar,
    AnimatedSidebarContent,
    AnimatedSidebarFooter,
    AnimatedSidebarGroup,
    AnimatedSidebarGroupLabel,
    AnimatedSidebarHeader,
    AnimatedSidebarInset,
    AnimatedSidebarMenu,
    AnimatedSidebarMenuButton,
    AnimatedSidebarMenuItem,
    AnimatedSidebarTrigger,
} from '@/components/motion/animated-sidebar';
import { agent, agentChat, logout, newAgentChat, schedules } from '@/routes';
import { edit as editProfile } from '@/routes/profile';
import type { BreadcrumbItem } from '@/types';

const chatTitle = (title: string) =>
    title.trim().replace(/^#{1,6}\s+/, '') || 'Untitled chat';

export default function AgentLayout({
    breadcrumbs = [],
    children,
}: {
    breadcrumbs?: BreadcrumbItem[];
    children: ReactNode;
}) {
    const { url, props } = usePage<{
        conversations?: { id: string; title: string }[];
        conversationID?: string;
    }>();
    const { name, conversations, conversationID } = props;
    const selected = conversations?.find((chat) => chat.id === conversationID);
    const inSettings = url.startsWith('/settings');
    const inSchedules = url.startsWith(schedules.url());
    const title = selected
        ? chatTitle(selected.title)
        : breadcrumbs.at(-1)?.title;

    return (
        <ChatApp sidebarWidth="15.5rem" className="h-svh rounded-none border-0">
            <AnimatedSidebar
                ariaLabel="Workspace"
                panelClassName="bg-sidebar border-border/60"
            >
                <AnimatedSidebarHeader className="px-3 py-2">
                    <AnimatedSidebarMenuButton
                        icon={<AppLogo />}
                        onSelect={() => router.visit(agent().url)}
                        className="rounded-md px-2 font-semibold text-foreground"
                    >
                        {name}
                    </AnimatedSidebarMenuButton>
                </AnimatedSidebarHeader>
                <AnimatedSidebarContent className="gap-3 py-0 [&_[aria-current=page]>span:first-child]:rounded-md [&_svg]:size-4">
                    <AnimatedSidebarGroup>
                        <AnimatedSidebarMenu>
                            <AnimatedSidebarMenuItem>
                                <AnimatedSidebarMenuButton
                                    icon={<Plus />}
                                    className="rounded-md text-foreground"
                                    onSelect={() =>
                                        router.visit(newAgentChat())
                                    }
                                >
                                    New chat
                                </AnimatedSidebarMenuButton>
                            </AnimatedSidebarMenuItem>
                            <AnimatedSidebarMenuItem>
                                <AnimatedSidebarMenuButton
                                    icon={<CalendarClock />}
                                    isActive={inSchedules}
                                    className="rounded-md"
                                    onSelect={() =>
                                        router.visit(schedules.url())
                                    }
                                >
                                    Schedules
                                </AnimatedSidebarMenuButton>
                            </AnimatedSidebarMenuItem>
                        </AnimatedSidebarMenu>
                    </AnimatedSidebarGroup>
                    {!!conversations?.length && (
                        <AnimatedSidebarGroup className="group-data-[state=collapsed]/sidebar:hidden">
                            <AnimatedSidebarGroupLabel className="mb-1 h-auto px-3 py-1 text-xs tracking-normal normal-case">
                                Recent chats
                            </AnimatedSidebarGroupLabel>
                            <AnimatedSidebarMenu>
                                {conversations.map((chat) => (
                                    <AnimatedSidebarMenuItem key={chat.id}>
                                        <AnimatedSidebarMenuButton
                                            isActive={
                                                conversationID === chat.id
                                            }
                                            className="min-h-8 rounded-md pr-9 font-normal"
                                            onSelect={() =>
                                                router.visit(agentChat(chat.id))
                                            }
                                        >
                                            {chatTitle(chat.title)}
                                        </AnimatedSidebarMenuButton>
                                        <ChatActions
                                            id={chat.id}
                                            title={chatTitle(chat.title)}
                                            selected={
                                                conversationID === chat.id
                                            }
                                        />
                                    </AnimatedSidebarMenuItem>
                                ))}
                            </AnimatedSidebarMenu>
                        </AnimatedSidebarGroup>
                    )}
                </AnimatedSidebarContent>
                <AnimatedSidebarFooter className="border-border/60 [&_[aria-current=page]>span:first-child]:rounded-md [&_svg]:size-4">
                    <AnimatedSidebarMenu>
                        <AnimatedSidebarMenuItem>
                            <AnimatedSidebarMenuButton
                                icon={<Settings />}
                                isActive={inSettings}
                                className="rounded-md"
                                onSelect={() => router.visit(editProfile().url)}
                            >
                                Settings
                            </AnimatedSidebarMenuButton>
                        </AnimatedSidebarMenuItem>
                        <AnimatedSidebarMenuItem>
                            <AnimatedSidebarMenuButton
                                icon={<LogOut />}
                                className="rounded-md"
                                onSelect={() => router.post(logout().url)}
                            >
                                Log out
                            </AnimatedSidebarMenuButton>
                        </AnimatedSidebarMenuItem>
                    </AnimatedSidebarMenu>
                </AnimatedSidebarFooter>
            </AnimatedSidebar>
            <AnimatedSidebarInset className="min-h-0">
                <header className="flex h-12 shrink-0 items-center gap-2 px-3">
                    <AnimatedSidebarTrigger className="rounded-md text-muted-foreground hover:bg-muted hover:text-foreground">
                        <PanelLeft aria-hidden className="size-4" />
                    </AnimatedSidebarTrigger>
                    {!inSettings && !inSchedules && (
                        <span
                            className="truncate text-sm font-medium"
                            title={title}
                        >
                            {title}
                        </span>
                    )}
                </header>
                <div className="min-h-0 flex-1 overflow-y-auto">{children}</div>
            </AnimatedSidebarInset>
        </ChatApp>
    );
}
