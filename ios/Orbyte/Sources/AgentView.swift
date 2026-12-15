import SwiftUI

/// One agent's conversation: what it said, the tools it ran, and a box to
/// talk to it. Permission prompts are answered from the bar at the bottom.
struct AgentView: View {
    @EnvironmentObject var live: Live
    let agentID: String
    let name: String

    @State private var mission: Mission?
    @State private var error: String?
    @State private var draft = ""
    @State private var sending = false
    @State private var answering: String?
    @State private var safari: WebLink?
    @State private var signingOff = false
    @FocusState private var typing: Bool

    private var agent: Agent? { mission?.agent }
    private var numbered: [(n: Int, item: ChatItem)] {
        let start = mission?.chatStart ?? 0
        return (mission?.chat ?? []).enumerated().map { (n: start + $0.offset, item: $0.element) }
    }
    private var needsPermission: Bool {
        guard agent?.status == "needs_input" else { return false }
        return mission?.activity == "blocked" || (mission?.attention ?? "").lowercased().contains("wants to use")
    }

    var body: some View {
        ScrollViewReader { proxy in
            ScrollView {
                // A plain VStack: the phone gets at most the last 40 items,
                // and a lazy stack estimating their heights could leave the
                // view scrolled past its content, drawing blank.
                VStack(alignment: .leading, spacing: 10) {
                    if let mission { MissionHeader(mission: mission, safari: $safari) }
                    if let so = mission?.signOff {
                        Card {
                            Label("\(name) is done: approve its changes?", systemImage: "signature")
                                .font(.subheadline.weight(.semibold)).foregroundStyle(.orange)
                            Text(so.line).font(.footnote).foregroundStyle(.secondary)
                            Button { signingOff = true } label: { Text("Review changes").frame(maxWidth: .infinity) }
                                .buttonStyle(.borderedProminent)
                                .controlSize(.large)
                        }
                    }
                    if let error { ErrorBanner(text: error).padding(.horizontal, -16) }
                    if let chat = mission?.chat, chat.isEmpty {
                        Text("No conversation yet.").font(.subheadline).foregroundStyle(.secondary)
                            .frame(maxWidth: .infinity).padding(.top, 40)
                    }
                    // Rows are numbered by their place in the whole conversation,
                    // so a row stays the same row as new ones arrive.
                    ForEach(numbered, id: \.n) { row in
                        ChatRow(item: row.item, agentName: name, role: agent?.role)
                    }
                    Color.clear.frame(height: 1).id("end")
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 12)
            }
            .scrollDismissesKeyboard(.interactively)
            .background(Color(.systemGroupedBackground))
            .onChange(of: (mission?.chatStart ?? 0) + (mission?.chat.count ?? 0)) { _ in
                proxy.scrollTo("end", anchor: .bottom)
            }
            .onChange(of: typing) { focused in
                if focused { withAnimation { proxy.scrollTo("end", anchor: .bottom) } }
            }
        }
        .safeAreaInset(edge: .bottom) { bottomBar }
        // A conversation fills the screen, as in Messages: no tab bar under the
        // message box. Back (top left) returns to the list it came from.
        .toolbar(.hidden, for: .tabBar)
        .navigationTitle(name)
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .principal) {
                VStack(spacing: 1) {
                    Text(name).font(.headline)
                    if let a = agent { Text(StatusInfo(a.status).label).font(.caption2).foregroundStyle(StatusInfo(a.status).color) }
                }
            }
            if let pr = agent?.pr, let url = URL(string: pr.url) {
                ToolbarItem(placement: .primaryAction) {
                    Button { safari = WebLink(url: url) } label: { Label("Open PR", systemImage: "arrow.triangle.pull") }
                }
            }
        }
        .sheet(item: $safari) { SafariView(url: $0.url).ignoresSafeArea() }
        .sheet(isPresented: $signingOff, onDismiss: { Task { await load() } }) {
            if let m = mission, let info = m.signOff {
                SignOffView(agentID: agentID, name: name, info: info, inPlan: m.inPlan, defaultChecks: m.checks ?? ["qa", "review"])
                    .environmentObject(live)
            }
        }
        .task(id: agentID) {
            while !Task.isCancelled {
                await load()
                try? await Task.sleep(nanoseconds: 2_500_000_000)
            }
        }
    }

    // MARK: Bottom bar

    @ViewBuilder private var bottomBar: some View {
        VStack(spacing: 0) {
            Divider()
            if let asking = mission?.asking {
                VStack(alignment: .leading, spacing: 10) {
                    Label("Claude Code asks before \(name) can start", systemImage: "questionmark.circle.fill")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.orange)
                    Text(asking.question).font(.subheadline.weight(.medium))
                    ForEach(Array(asking.options.enumerated()), id: \.offset) { i, option in
                        answer(option, "\(i + 1)", prominent: i == 0)
                    }
                }
                .padding(12)
            } else if needsPermission {
                VStack(alignment: .leading, spacing: 10) {
                    Label(mission?.attention ?? "\(name) wants permission", systemImage: "hand.raised.fill")
                        .font(.subheadline.weight(.medium))
                        .foregroundStyle(.orange)
                        .lineLimit(4)
                    HStack(spacing: 8) {
                        answer("Deny", "deny", role: .destructive, prominent: false)
                        answer("Always", "always", prominent: false)
                        answer("Allow", "allow", prominent: true)
                    }
                }
                .padding(12)
            } else {
                HStack(alignment: .bottom, spacing: 8) {
                    TextField(agent?.status == "needs_input" ? "Answer \(name)…" : "Message \(name)…", text: $draft, axis: .vertical)
                        .lineLimit(1...6)
                        .focused($typing)
                        .padding(.horizontal, 14).padding(.vertical, 9)
                        .background(Color(.secondarySystemGroupedBackground), in: RoundedRectangle(cornerRadius: 20, style: .continuous))
                    Button { send() } label: {
                        Image(systemName: sending ? "ellipsis.circle.fill" : "arrow.up.circle.fill")
                            .font(.system(size: 32))
                            .symbolRenderingMode(.hierarchical)
                    }
                    .disabled(draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || sending)
                    .accessibilityLabel("Send")
                }
                .padding(.horizontal, 12).padding(.vertical, 8)
            }
        }
        .background(.bar)
    }

    private func answer(_ title: String, _ choice: String, role: ButtonRole? = nil, prominent: Bool) -> some View {
        Button(role: role) {
            answering = choice
            Task {
                error = await live.act { try await $0.answer(agentID, choice: choice) }
                answering = nil
                await load()
            }
        } label: {
            ZStack {
                Text(title).opacity(answering == choice ? 0 : 1)
                if answering == choice { ProgressView() }
            }
            .frame(maxWidth: .infinity)
        }
        .modifier(Prominence(prominent: prominent))
        .tint(choice == "deny" ? Color.red : prominent ? Color("AccentColor") : Color(.label))
        .controlSize(.large)
        .disabled(answering != nil)
    }

    private func send() {
        let text = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return }
        sending = true
        Task {
            error = await live.act { try await $0.send(agentID, text: text) }
            if error == nil { draft = "" }
            sending = false
            await load()
        }
    }

    private func load() async {
        guard let api = live.api else { return }
        do {
            let m = try await api.mission(agentID)
            // Keep what is on screen when nothing changed: redrawing an
            // unchanged conversation every 2.5 s is what made it flicker.
            if m.chat != mission?.chat || m.chatStart != mission?.chatStart || m.agent.status != mission?.agent.status
                || m.attention != mission?.attention || m.activity != mission?.activity || (m.signOff == nil) != (mission?.signOff == nil)
                || (m.asking == nil) != (mission?.asking == nil) {
                mission = m
            }
            error = nil
        } catch is CancellationError {
        } catch {
            self.error = error.localizedDescription
        }
    }
}

private struct MissionHeader: View {
    let mission: Mission
    @Binding var safari: WebLink?

    var body: some View {
        Card {
            HStack(spacing: 10) {
                Avatar(name: mission.agent.name, role: mission.agent.role, size: 40)
                VStack(alignment: .leading, spacing: 4) {
                    HStack(spacing: 6) {
                        Text(Role.label(mission.agent.role)).font(.subheadline.weight(.semibold))
                        if let m = mission.agent.mission, !m.isEmpty { MissionTag(key: m) }
                    }
                    StatusPill(status: mission.agent.status)
                }
            }
            if let t = mission.title, !t.isEmpty {
                Text(t).font(.subheadline).foregroundStyle(.secondary).lineLimit(3)
            }
            if let pr = mission.agent.pr {
                Button {
                    if let u = URL(string: pr.url) { safari = WebLink(url: u) }
                } label: {
                    HStack(spacing: 8) {
                        Image(systemName: "arrow.triangle.pull")
                        VStack(alignment: .leading, spacing: 2) {
                            Text("#\(pr.number) \(pr.title)").font(.subheadline.weight(.medium)).lineLimit(2)
                                .foregroundStyle(Color.primary)
                            CIBadge(ci: pr.ci)
                        }
                        Spacer()
                        Image(systemName: "arrow.up.right").font(.caption.weight(.bold)).foregroundStyle(.secondary)
                    }
                    .padding(10)
                    .background(Color(.tertiarySystemGroupedBackground), in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.bottom, 4)
    }
}

/// What Orbyte told Core about the crew: one line that opens into the list.
struct CrewUpdates: View {
    let updates: [String]
    let withMessage: Bool
    @State private var open = false

    var body: some View {
        VStack(alignment: .trailing, spacing: 6) {
            Button { withAnimation(.easeInOut(duration: 0.15)) { open.toggle() } } label: {
                HStack(spacing: 6) {
                    Circle().fill(Color("AccentColor")).frame(width: 6, height: 6)
                    Text(withMessage
                         ? "\(updates.count) crew update\(updates.count == 1 ? "" : "s") went to Core with your message"
                         : "Orbyte told Core about \(updates.count) crew update\(updates.count == 1 ? "" : "s")")
                    Image(systemName: "chevron.right").font(.caption2.weight(.bold))
                        .rotationEffect(.degrees(open ? 90 : 0))
                }
                .font(.caption)
                .foregroundStyle(.secondary)
            }
            .buttonStyle(.plain)
            if open {
                VStack(alignment: .leading, spacing: 4) {
                    ForEach(Array(updates.enumerated()), id: \.offset) { _, u in
                        Text("• " + u).font(.caption).foregroundStyle(.secondary)
                    }
                }
                .padding(10)
                .background(Color(.secondarySystemGroupedBackground), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            }
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
        .padding(.leading, 48)
    }
}

/// One line of the conversation.
struct ChatRow: View {
    let item: ChatItem
    let agentName: String
    let role: String?
    @State private var open = false

    var body: some View {
        switch item.kind {
        case "user":
            if let updates = item.updates, !updates.isEmpty {
                VStack(alignment: .trailing, spacing: 6) {
                    CrewUpdates(updates: updates, withMessage: !(item.text ?? "").isEmpty)
                    if !(item.text ?? "").isEmpty { user }
                }
            } else {
                user
            }
        case "assistant": assistant
        case "tool": tool
        default: note
        }
    }

    private var user: some View {
        let mine = (item.from ?? "You") == "You"
        return VStack(alignment: .trailing, spacing: 3) {
            if !mine, let from = item.from { Text(from).font(.caption2.weight(.semibold)).foregroundStyle(.secondary) }
            Text(item.text ?? "")
                .font(.body)
                .textSelection(.enabled)
                .padding(.horizontal, 13).padding(.vertical, 9)
                .foregroundStyle(mine ? Color.white : Color.primary)
                .background(mine ? Color.accentColor : Color(.tertiarySystemGroupedBackground),
                            in: RoundedRectangle(cornerRadius: 18, style: .continuous))
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
        .padding(.leading, 48)
    }

    private var assistant: some View {
        HStack(alignment: .top, spacing: 8) {
            Avatar(name: agentName, role: role, size: 24)
            MarkdownText(text: item.text ?? "")
                .font(.body)
                .textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.vertical, 2)
    }

    private var tool: some View {
        VStack(alignment: .leading, spacing: 6) {
            Button { withAnimation(.easeInOut(duration: 0.15)) { open.toggle() } } label: {
                HStack(spacing: 8) {
                    Image(systemName: icon).font(.caption.weight(.semibold))
                        .foregroundStyle(item.error == true ? Color.red : Color.secondary)
                        .frame(width: 16)
                    Text(item.tool ?? "Tool").font(.caption.weight(.semibold)).foregroundStyle(Color.primary)
                    Text(item.input ?? "").font(.caption.monospaced()).foregroundStyle(.secondary).lineLimit(1)
                    Spacer(minLength: 0)
                    if item.done != true { ProgressView().controlSize(.mini) }
                    Image(systemName: "chevron.right").font(.caption2.weight(.bold)).foregroundStyle(.tertiary)
                        .rotationEffect(.degrees(open ? 90 : 0))
                }
            }
            .buttonStyle(.plain)
            if open, let r = item.result, !r.isEmpty {
                Text(r)
                    .font(.caption2.monospaced())
                    .foregroundStyle(item.error == true ? Color.red : Color.secondary)
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(8)
                    .background(Color(.tertiarySystemGroupedBackground), in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            }
        }
        .padding(.horizontal, 10).padding(.vertical, 7)
        .background(Color(.secondarySystemGroupedBackground), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .padding(.leading, 32)
    }

    private var icon: String {
        switch item.tool ?? "" {
        case "Bash": return "terminal"
        case "Read": return "doc.text"
        case "Edit", "MultiEdit", "Write": return "pencil"
        case "Grep", "Glob": return "magnifyingglass"
        case "WebFetch", "WebSearch": return "globe"
        case "Task", "Agent": return "person.2"
        case "TodoWrite": return "checklist"
        default: return "wrench.and.screwdriver"
        }
    }

    private var note: some View {
        Text(item.text ?? "")
            .font(.caption)
            .foregroundStyle(.secondary)
            .multilineTextAlignment(.center)
            .frame(maxWidth: .infinity)
            .padding(.vertical, 2)
    }
}
