import SwiftUI

/// Every running agent on the selected computer.
struct CrewView: View {
    @EnvironmentObject var live: Live

    private var core: [Agent] { live.crew.filter { $0.role == "core" } }
    private var rest: [Agent] { live.crew.filter { $0.role != "core" } }

    /// The crew by project (repository), the busiest first.
    private var projects: [(name: String, agents: [Agent])] {
        Dictionary(grouping: rest) { $0.repo ?? "Other" }
            .map { (name: $0.key, agents: $0.value) }
            .sorted { a, b in
                let na = a.agents.filter(\.needs).count, nb = b.agents.filter(\.needs).count
                return na != nb ? na > nb : a.name < b.name
            }
    }

    var body: some View {
        NavigationStack {
            List {
                if let error = live.error {
                    Section { Label(error, systemImage: "wifi.exclamationmark").font(.footnote).foregroundStyle(.red) }
                }
                if !core.isEmpty {
                    Section("Orchestrator") {
                        ForEach(core) { a in NavigationLink(value: a) { AgentRow(agent: a) } }
                    }
                }
                if rest.isEmpty && live.loaded {
                    Section {
                        Text("No agents running. Start a mission on your computer, or approve a plan.")
                            .font(.subheadline).foregroundStyle(.secondary)
                    }
                }
                ForEach(projects, id: \.name) { project in
                    Section {
                        ForEach(project.agents) { a in NavigationLink(value: a) { AgentRow(agent: a) } }
                    } header: {
                        ProjectHeader(name: project.name, agents: project.agents)
                    }
                }
            }
            .listStyle(.insetGrouped)
            .refreshable { await live.refresh() }
            .navigationTitle("Crew")
            .toolbar { ToolbarItem(placement: .navigationBarLeading) { HostSwitcher() } }
            .navigationDestination(for: Agent.self) { a in AgentView(agentID: a.id, name: a.name) }
            .navigationDestination(for: Route.self) { route in
                switch route {
                case .agent(let id, let name): AgentView(agentID: id, name: name)
                case .plan(let key): PlanView(key: key)
                }
            }
        }
    }
}

struct AgentRow: View {
    let agent: Agent

    var body: some View {
        HStack(spacing: 12) {
            Avatar(name: agent.name, role: agent.role, size: 40)
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Text(agent.name).font(.body.weight(.semibold))
                    Text(Role.label(agent.role)).font(.caption).foregroundStyle(.secondary)
                }
                HStack(spacing: 6) {
                    StatusPill(status: agent.status)
                    if let m = agent.mission, !m.isEmpty { MissionTag(key: m) }
                    if let pr = agent.pr { Text("#\(pr.number)").font(.caption.monospacedDigit()).foregroundStyle(.secondary) }
                }
            }
            Spacer(minLength: 0)
            if agent.needs {
                Circle().fill(Color.orange).frame(width: 9, height: 9).accessibilityLabel("Needs you")
            }
        }
        .padding(.vertical, 4)
    }
}

/// Picks which paired computer the app shows.
struct HostSwitcher: View {
    @EnvironmentObject var store: HostStore
    @EnvironmentObject var live: Live

    var body: some View {
        Menu {
            ForEach(store.hosts) { h in
                Button {
                    live.select(h)
                } label: {
                    if h.id == live.host?.id { Label(h.name, systemImage: "checkmark") } else { Text(h.name) }
                }
            }
        } label: {
            HStack(spacing: 6) {
                Circle()
                    .fill(live.error == nil ? (live.loaded ? Color.green : Color.gray) : Color.red)
                    .frame(width: 8, height: 8)
                Text(live.host?.name ?? "ORBYTE")
                    .font(.subheadline.weight(.medium))
                    .lineLimit(1)
                    .frame(maxWidth: 160, alignment: .leading)
                if store.hosts.count > 1 { Image(systemName: "chevron.down").font(.caption2.weight(.bold)) }
            }
            .foregroundStyle(Color.primary)
        }
        .disabled(store.hosts.count < 2)
        .accessibilityLabel("Computer: \(live.host?.name ?? "none")")
    }
}

/// A project's name and what its agents are doing right now.
struct ProjectHeader: View {
    let name: String
    let agents: [Agent]

    private var summary: String {
        let working = agents.filter { ["working", "starting", "pr_open", "ci_pending"].contains($0.status) }.count
        let needs = agents.filter { $0.status == "needs_input" }.count
        let ready = agents.filter { $0.status == "pr_ready" }.count
        let failing = agents.filter { $0.status == "ci_failed" }.count
        var parts: [String] = []
        if needs > 0 { parts.append("\(needs) need\(needs == 1 ? "s" : "") you") }
        if ready > 0 { parts.append("\(ready) to merge") }
        if failing > 0 { parts.append("\(failing) CI failed") }
        if working > 0 { parts.append("\(working) working") }
        return parts.isEmpty ? "Idle" : parts.joined(separator: " · ")
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(name).font(.subheadline.weight(.semibold)).foregroundStyle(Color.primary).textCase(nil)
            Text(summary).font(.caption).foregroundStyle(.secondary).textCase(nil)
        }
        .padding(.bottom, 2)
    }
}
