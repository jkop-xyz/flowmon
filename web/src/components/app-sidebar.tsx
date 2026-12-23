import { Fragment } from "react"
import { useLocation } from "react-router"

import { AreaChip } from "@/components/area-chip"
import { NavLink } from "@/components/link"
import { Logo } from "@/components/page"
import {
  Sidebar,
  SidebarContent,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarSeparator,
  useSidebar,
} from "@/components/ui/sidebar"
import { useSession } from "@/hooks/use-can"
import { ofKind, ofKinds, sourceKinds, useAttention } from "@/lib/attention"
import { navGroups, routeMeta, visibleNavItems } from "@/lib/navigation"
import { cn } from "@/lib/utils"

type Badge = { n: number; label: (n: number) => string }

/** What the tooltip of an item says in the rail: its name, and what its badge counts. */
function tooltipOf(title: string, ready: boolean, badge?: Badge) {
  const name = ready ? title : `${title} (coming soon)`
  return badge && badge.n > 0 ? `${name}, ${badge.label(badge.n)}` : name
}

export function AppSidebar() {
  const { pathname } = useLocation()
  const active = routeMeta(pathname).activePath
  // The phone's sheet has done its job once a link is followed, and while it is open it keeps focus off the page.
  const { setOpenMobile } = useSidebar()
  const items = visibleNavItems(useSession()?.permissions ?? [])
  const attention = useAttention()
  const badges: Record<string, Badge> = {
    "/sources": { n: ofKinds(attention, sourceKinds).length, label: (n) => `${n} ${n === 1 ? "thing needs" : "things need"} attention` },
    "/notifications": { n: ofKind(attention, "channel-failing").length, label: (n) => `${n} failing ${n === 1 ? "Channel" : "Channels"}` },
  }

  return (
    <Sidebar collapsible="icon">
      <SidebarHeader>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton size="lg" asChild>
              {/* The logo starts over: the Overview as it opens the first time, on the default time range and every Exporter. */}
              <NavLink to="/" reset onClick={() => setOpenMobile(false)}>
                <Logo className="size-8!" />
                <span className="font-semibold">Flowmon</span>
              </NavLink>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarHeader>
      <nav aria-label="Main" className="flex min-h-0 flex-1 flex-col">
      <SidebarContent>
        {navGroups.map((group, i) => {
          const groupItems = items.filter((item) => item.group === group)
          if (groupItems.length === 0) return null
          return (
        <Fragment key={group}>
        {/* Icon-only mode hides the labels; this divider keeps the groups apart. */}
        {i > 0 && <SidebarSeparator className="mx-3 hidden group-data-[collapsible=icon]:block" />}
        <SidebarGroup>
          <SidebarGroupLabel>{group}</SidebarGroupLabel>
          <SidebarGroupContent>
            <SidebarMenu>
              {/* data-area: each item's hover and highlight take its own colour, not the page's. */}
              {groupItems.map((item) => (
                <SidebarMenuItem key={item.path} data-area={item.area}>
                  <SidebarMenuButton
                    asChild
                    isActive={active === item.path}
                    tooltip={tooltipOf(item.title, item.ready, badges[item.path])}
                    className={cn(
                      "h-10 group-data-[collapsible=icon]:p-1!",
                      !item.ready && "text-muted-foreground",
                    )}
                  >
                    <NavLink to={item.path} end onClick={() => setOpenMobile(false)}>
                      <AreaChip
                        area={item.area}
                        icon={item.icon}
                        className="group-data-[collapsible=icon]:size-6 group-data-[active=true]/menu-button:bg-area group-data-[active=true]/menu-button:text-white"
                      />
                      <span>{item.title}</span>
                    </NavLink>
                  </SidebarMenuButton>
                  {!item.ready && <SidebarMenuBadge className="text-muted-foreground">Soon</SidebarMenuBadge>}
                  {(badges[item.path]?.n ?? 0) > 0 && (
                    <SidebarMenuBadge
                      role="img"
                      aria-label={badges[item.path].label(badges[item.path].n)}
                      // In the rail the badge stays, as a small count on the corner of the icon.
                      className="bg-warning/15 text-warning-foreground dark:bg-warning/20 peer-hover/menu-button:text-warning-foreground peer-data-active/menu-button:text-warning-foreground group-data-[collapsible=icon]:flex group-data-[collapsible=icon]:top-0! group-data-[collapsible=icon]:right-0 group-data-[collapsible=icon]:h-4 group-data-[collapsible=icon]:min-w-4 group-data-[collapsible=icon]:bg-sidebar group-data-[collapsible=icon]:px-0.5 group-data-[collapsible=icon]:text-[10px] group-data-[collapsible=icon]:ring-1 group-data-[collapsible=icon]:ring-warning"
                    >
                      {badges[item.path].n}
                    </SidebarMenuBadge>
                  )}
                </SidebarMenuItem>
              ))}
            </SidebarMenu>
          </SidebarGroupContent>
        </SidebarGroup>
        </Fragment>
          )
        })}
      </SidebarContent>
      </nav>
    </Sidebar>
  )
}
