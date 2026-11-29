import SwiftUI

/// Where a tap goes.
enum Route: Hashable {
    case agent(id: String, name: String)
    case plan(key: String)
}

/// What needs you: permission prompts, questions, plans and PRs to merge.
struct InboxView: View {
    @EnvironmentObject var live: Live
    @State private var path: [Route] = []

    var body: some View {
        NavigationStack(path: $path) {
            ScrollView {
                VStack(spacing: 12) {
                    if let error = live.error { ErrorBanner(text: error) }
                    if live.needs.isEmpty {
                        if live.loaded { AllClear(crew: live.crew.count) } else if live.error == nil { ProgressView().padding(.top, 80) }
                    } else {
                        ForEach(live.needs, id: \.stableID) { item in
                            NeedCard(item: item, path: $path)
                                .padding(.horizontal)
                                .transition(.asymmetric(insertion: .opacity, removal: .move(edge: .trailing).combined(with: .opacity)))
                        }
                    }
                }
                .padding(.vertical, 8)
            }
            .background(Color(.systemGroupedBackground))
            .refreshable { await live.refresh() }
            .navigationTitle("Needs you")
            .toolbar { ToolbarItem(placement: .navigationBarLeading) { HostSwitcher() } }
            .onAppear {
                if let r = live.pendingRoute { path = [r]; live.pendingRoute = nil }
            }
            .navigationDestination(for: Route.self) { route in
                switch route {
                case .agent(let id, let name): AgentView(agentID: id, name: name)
                case .plan(let key): PlanView(key: key)
                }
            }
        }
    }
}

private struct AllClear: View {
    var crew: Int

    var body: some View {
        VStack(spacing: 10) {
            Image(systemName: "checkmark.circle.fill")
                .font(.system(size: 48))
                .foregroundStyle(.green)
            Text("Nothing needs you").font(.title3.weight(.semibold))
            Text(crew == 0 ? "No agents are running." : "\(crew) agent\(crew == 1 ? " is" : "s are") on it. You'll see permission prompts, plans and PRs here.")
                .font(.subheadline)
                .foregroundStyle(.secondary)
                .multilineTextAlignment(.center)
        }
        .padding(.horizontal, 32)
        .padding(.top, 90)
    }
}

struct NeedCard: View {
    @EnvironmentObject var live: Live
    let item: NeedItem
    @Binding var path: [Route]
    @State private var busy: String?
    @State private var failure: String?
    @State private var safari: WebLink?
    @State private var signingOff = false

    var body: some View {
        Card {
            header
            MarkdownText(text: item.kind == "plan" ? (item.plan?.summary ?? item.text)
                         : item.kind == "choice" ? "Claude Code asks: " + item.text : item.text)
                .font(.body)
                .lineLimit(item.kind == "plan" ? 2 : (item.kind == "permission" ? 5 : 3))
                .fixedSize(horizontal: false, vertical: true)
            details
            if let failure { Text(failure).font(.footnote).foregroundStyle(.red) }
            actions
        }
        .contentShape(Rectangle())
        .onTapGesture { open() }
        .sheet(item: $safari) { SafariView(url: $0.url).ignoresSafeArea() }
        .sheet(isPresented: $signingOff) {
            if let info = item.signOff, let id = item.id {
                SignOffView(agentID: id, name: item.name ?? "Dev", info: info, inPlan: item.inPlan, defaultChecks: item.checks ?? ["qa", "review"])
                    .environmentObject(live)
            }
        }
    }

    private var header: some View {
        HStack(spacing: 10) {
            Avatar(name: item.name ?? "Core", role: item.kind == "plan" ? "core" : item.role, size: 34)
            VStack(alignment: .leading, spacing: 2) {
                Text(Notifier.title(for: item)).font(.subheadline.weight(.semibold))
                HStack(spacing: 6) {
                    if let m = item.mission, !m.isEmpty { MissionTag(key: m) }
                    if let r = item.role, item.kind != "plan" { Text(Role.label(r)).font(.caption).foregroundStyle(.secondary) }
                }
            }
            Spacer()
            if let at = item.at { Text(at.ago).font(.caption).foregroundStyle(.secondary) }
        }
    }

    @ViewBuilder private var details: some View {
        if let pr = item.pr {
            HStack(spacing: 8) {
                Image(systemName: "arrow.triangle.pull").foregroundStyle(.secondary)
                Text("#\(pr.number)").font(.subheadline.monospacedDigit().weight(.medium))
                CIBadge(ci: pr.ci)
                Spacer()
            }
        }
        if let so = item.signOff {
            Label(so.line, systemImage: "doc.text.magnifyingglass")
                .font(.footnote).foregroundStyle(.secondary)
        }
        if let plan = item.plan {
            let n = plan.tasks?.count ?? 0
            Label("\(n) task\(n == 1 ? "" : "s") · \(plan.repo)", systemImage: "list.bullet.rectangle")
                .font(.footnote).foregroundStyle(.secondary)
        }
    }

    @ViewBuilder private var actions: some View {
        switch item.kind {
        case "permission":
            HStack(spacing: 8) {
                button("Deny", choice: "deny", role: .destructive, prominent: false)
                button("Always", choice: "always", prominent: false)
                button("Allow", choice: "allow", prominent: true)
            }
        case "signoff":
            Button { signingOff = true } label: { Text("Review changes").frame(maxWidth: .infinity) }
                .buttonStyle(.borderedProminent)
                .controlSize(.large)
        case "choice":
            VStack(spacing: 8) {
                ForEach(Array((item.options ?? []).enumerated()), id: \.offset) { i, option in
                    button(option, choice: "\(i + 1)", prominent: i == 0)
                }
            }
        case "plan":
            HStack(spacing: 8) {
                Button { open() } label: { Text("Review plan").frame(maxWidth: .infinity) }
                    .buttonStyle(.borderedProminent)
            }
            .controlSize(.large)
        case "merge":
            HStack(spacing: 8) {
                Button { open() } label: { Text("Conversation").frame(maxWidth: .infinity) }.buttonStyle(.bordered).tint(Color(.label))
                Button {
                    if let s = item.pr?.url, let u = URL(string: s) { safari = WebLink(url: u) }
                } label: { Label("Open PR", systemImage: "arrow.up.right").frame(maxWidth: .infinity) }
                    .buttonStyle(.borderedProminent)
            }
            .controlSize(.large)
        default:
            Button { open() } label: { Label("Reply", systemImage: "arrowshape.turn.up.left.fill").frame(maxWidth: .infinity) }
                .buttonStyle(.borderedProminent)
                .controlSize(.large)
        }
    }

    private func button(_ title: String, choice: String, role: ButtonRole? = nil, prominent: Bool) -> some View {
        Button(role: role) {
            guard let id = item.id else { return }
            busy = choice
            failure = nil
            Task {
                failure = await live.act { try await $0.answer(id, choice: choice) }
                busy = nil
            }
        } label: {
            ZStack {
                Text(title).opacity(busy == choice ? 0 : 1)
                if busy == choice { ProgressView() }
            }
            .frame(maxWidth: .infinity)
        }
        .modifier(Prominence(prominent: prominent))
        .tint(choice == "deny" ? Color.red : prominent ? Color("AccentColor") : Color(.label))
        .controlSize(.large)
        .disabled(busy != nil)
    }

    private func open() {
        if item.kind == "plan", let key = item.plan?.key ?? item.mission {
            path.append(.plan(key: key))
        } else if let id = item.id {
            path.append(.agent(id: id, name: item.name ?? "Agent"))
        }
    }
}

struct Prominence: ViewModifier {
    var prominent: Bool
    func body(content: Content) -> some View {
        if prominent { content.buttonStyle(.borderedProminent) } else { content.buttonStyle(.bordered) }
    }
}
