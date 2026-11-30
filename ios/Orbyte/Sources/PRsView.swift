import SwiftUI

/// Every pull and merge request the crew opened: what's ready to merge, what
/// needs fixing, what's still in review, and what's merged.
struct PRsView: View {
    @EnvironmentObject var live: Live
    @State private var filter: Filter = .open
    @State private var project: String?   // nil: all projects
    @State private var safari: WebLink?
    @State private var path: [Route] = []

    enum Filter: String, CaseIterable { case open = "Open", merged = "Merged", all = "All" }

    private var inProject: [PRItem] { live.prs.filter { project == nil || $0.repo == project } }
    private var projects: [String] { Array(Set(live.prs.map(\.repo))).sorted() }

    private func count(_ f: Filter) -> Int { inProject.filter { matches($0, f) }.count }

    private func matches(_ p: PRItem, _ f: Filter) -> Bool {
        switch f {
        case .open: return p.state == "open"
        case .merged: return p.state == "merged"
        case .all: return true
        }
    }

    private func conversation(for p: PRItem) -> (() -> Void)? {
        guard p.live else { return nil }
        return { path.append(.agent(id: p.agentId, name: p.agent)) }
    }

    private var sections: [(PRItem.Stage, [PRItem])] {
        let shown = inProject.filter { matches($0, filter) }
        return PRItem.Stage.allCases.compactMap { stage in
            let items = shown.filter { $0.stage == stage }
            return items.isEmpty ? nil : (stage, items)
        }
    }

    var body: some View {
        NavigationStack(path: $path) {
            List {
                Section {
                    VStack(alignment: .leading, spacing: 12) {
                        Menu {
                            Button { project = nil } label: {
                                if project == nil { Label("All projects", systemImage: "checkmark") } else { Text("All projects") }
                            }
                            ForEach(projects, id: \.self) { p in
                                Button { project = p } label: {
                                    if project == p { Label(p, systemImage: "checkmark") } else { Text(p) }
                                }
                            }
                        } label: {
                            HStack(spacing: 6) {
                                Text("Project").foregroundStyle(.secondary)
                                Text(project ?? "All projects").fontWeight(.semibold).foregroundStyle(Color.primary)
                                Image(systemName: "chevron.up.chevron.down").font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                            }
                            .font(.subheadline)
                        }
                        Picker("Show", selection: $filter) {
                            ForEach(Filter.allCases, id: \.self) { f in Text("\(f.rawValue) \(count(f))").tag(f) }
                        }
                        .pickerStyle(.segmented)
                    }
                    .listRowBackground(Color.clear)
                    .listRowInsets(EdgeInsets(top: 4, leading: 4, bottom: 4, trailing: 4))
                }
                if let error = live.error {
                    Section { Label(error, systemImage: "wifi.exclamationmark").font(.footnote).foregroundStyle(.red) }
                }
                if sections.isEmpty && live.loaded {
                    Section {
                        VStack(spacing: 8) {
                            Image(systemName: "arrow.triangle.pull").font(.largeTitle).foregroundStyle(.secondary)
                            Text(filter == .merged ? "Nothing merged yet" : "No open pull requests")
                                .font(.headline)
                            Text("PRs and MRs your agents open show up here.")
                                .font(.subheadline).foregroundStyle(.secondary)
                        }
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 24)
                    }
                }
                ForEach(sections, id: \.0) { stage, items in
                    Section {
                        ForEach(items) { p in
                            PRRow(pr: p, showProject: project == nil, open: {
                                if let u = URL(string: p.url) { safari = WebLink(url: u) }
                            }, conversation: conversation(for: p))
                        }
                    } header: {
                        HStack(spacing: 6) {
                            Text(stage.title)
                            Text("\(items.count)").foregroundStyle(.secondary)
                        }
                    } footer: {
                        if stage == .ready {
                            Text("Checks passed and no conflicts. Tap to open it and merge.")
                        }
                    }
                }
            }
            .listStyle(.insetGrouped)
            .refreshable { await live.refresh() }
            .navigationTitle("Pull requests")
            .toolbar { ToolbarItem(placement: .navigationBarLeading) { HostSwitcher() } }
            .navigationDestination(for: Route.self) { route in
                switch route {
                case .agent(let id, let name): AgentView(agentID: id, name: name)
                case .plan(let key): PlanView(key: key)
                }
            }
            .sheet(item: $safari) { SafariView(url: $0.url).ignoresSafeArea() }
            .onChange(of: projects) { list in
                if let p = project, !list.contains(p) { project = nil }
            }
        }
    }
}

struct PRRow: View {
    let pr: PRItem
    var showProject: Bool
    var open: () -> Void
    var conversation: (() -> Void)?

    private var color: Color {
        switch pr.stage {
        case .merged: return .purple
        case .closed: return .red
        case .fixing: return .orange
        case .progress: return .secondary
        case .ready: return .green
        }
    }

    var body: some View {
        Button(action: open) {
            HStack(alignment: .top, spacing: 12) {
                Image(systemName: pr.state == "merged" ? "arrow.triangle.merge" : (pr.state == "closed" ? "xmark.circle" : "arrow.triangle.pull"))
                    .font(.body.weight(.semibold))
                    .foregroundStyle(color)
                    .frame(width: 24)
                    .padding(.top, 2)
                VStack(alignment: .leading, spacing: 5) {
                    Text(pr.title).font(.body.weight(.medium)).foregroundStyle(Color.primary).multilineTextAlignment(.leading)
                    HStack(spacing: 6) {
                        Text(pr.ref).font(.subheadline.monospacedDigit())
                        if showProject { Text("· \(pr.repo)").lineLimit(1) }
                        Text("· \(pr.agent)")
                        if let at = pr.at, !at.ago.isEmpty { Text("· \(at.ago)") }
                    }
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                    if pr.state == "open" {
                        HStack(spacing: 10) {
                            if pr.conflict == true {
                                Label("Conflicts", systemImage: "exclamationmark.triangle.fill").font(.caption.weight(.medium)).foregroundStyle(.orange)
                            }
                            if pr.draft == true {
                                Label("Draft", systemImage: "pencil.circle").font(.caption.weight(.medium)).foregroundStyle(.secondary)
                            }
                            CIBadge(ci: pr.ci)
                        }
                    }
                }
                Spacer(minLength: 0)
                Image(systemName: "arrow.up.right").font(.caption.weight(.bold)).foregroundStyle(.tertiary).padding(.top, 4)
            }
            .padding(.vertical, 4)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .swipeActions(edge: .trailing) {
            if let conversation {
                Button(action: conversation) { Label("Conversation", systemImage: "bubble.left.and.bubble.right") }
                    .tint(Color("AccentColor"))
            }
        }
        .contextMenu {
            Button { open() } label: { Label("Open \(pr.kind) in Safari", systemImage: "safari") }
            if let conversation {
                Button(action: conversation) {
                    Label("\(pr.agent)'s conversation", systemImage: "bubble.left.and.bubble.right")
                }
            }
            Button { UIPasteboard.general.string = pr.url } label: { Label("Copy link", systemImage: "link") }
        }
    }
}
