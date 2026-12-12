import SwiftUI

/// Core's plan for a mission: approve it to start the crew, or ask for changes.
struct PlanView: View {
    @EnvironmentObject var live: Live
    @Environment(\.dismiss) private var dismiss
    let key: String

    @State private var plan: Plan?
    @State private var error: String?
    @State private var approving = false
    @State private var revising = false
    @State private var feedback = ""
    @State private var sendingFeedback = false

    var body: some View {
        List {
            if let error {
                Section { Label(error, systemImage: "exclamationmark.triangle.fill").font(.footnote).foregroundStyle(.red) }
            }
            if let plan {
                Section {
                    VStack(alignment: .leading, spacing: 10) {
                        HStack(spacing: 8) {
                            MissionTag(key: plan.key)
                            Text(plan.repo).font(.caption.monospaced()).foregroundStyle(.secondary)
                            Spacer()
                            PlanStatus(status: plan.status)
                        }
                        MarkdownText(text: plan.summary).font(.body)
                    }
                    .padding(.vertical, 4)
                }
                Section("Tasks · \(plan.tasks?.count ?? 0)") {
                    let tasks = plan.tasks ?? []
                    let numbers = Dictionary(tasks.enumerated().map { ($0.element.id, $0.offset + 1) }, uniquingKeysWith: { a, _ in a })
                    ForEach(Array(tasks.enumerated()), id: \.element.id) { i, t in
                        TaskRow(index: i + 1, task: t, after: (t.dependsOn ?? []).map { numbers[$0].map(String.init) ?? $0 })
                    }
                }
            } else if error == nil {
                Section { HStack { Spacer(); ProgressView(); Spacer() } }
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("Plan")
        .navigationBarTitleDisplayMode(.inline)
        .refreshable { await load() }
        .safeAreaInset(edge: .bottom) {
            if plan?.status == "proposed" {
                VStack(spacing: 8) {
                    Button {
                        approving = true
                        Task {
                            var updated: Plan?
                            error = await live.act { updated = try await $0.approve(key) }
                            if let updated { plan = updated }
                            approving = false
                        }
                    } label: {
                        ZStack {
                            Label("Approve and start", systemImage: "play.fill").opacity(approving ? 0 : 1)
                            if approving { ProgressView().tint(.white) }
                        }
                        .frame(maxWidth: .infinity)
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.large)
                    Button { revising = true } label: { Text("Ask for changes").frame(maxWidth: .infinity) }
                        .buttonStyle(.bordered)
                        .tint(Color(.label))
                        .controlSize(.large)
                }
                .disabled(approving || sendingFeedback)
                .padding(.horizontal).padding(.vertical, 10)
                .background(.bar)
            }
        }
        .sheet(isPresented: $revising) { reviseSheet }
        .task(id: key) { await load() }
    }

    private var reviseSheet: some View {
        NavigationStack {
            VStack(alignment: .leading, spacing: 12) {
                Text("Tell Core what to change. It rewrites the plan and asks you again.")
                    .font(.subheadline).foregroundStyle(.secondary)
                TextEditor(text: $feedback)
                    .padding(8)
                    .background(Color(.secondarySystemGroupedBackground), in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                    .frame(minHeight: 180)
                Spacer()
            }
            .padding()
            .background(Color(.systemGroupedBackground))
            .navigationTitle("Ask for changes")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Cancel") { revising = false } }
                ToolbarItem(placement: .confirmationAction) {
                    Button(sendingFeedback ? "Sending…" : "Send") {
                        let text = feedback.trimmingCharacters(in: .whitespacesAndNewlines)
                        sendingFeedback = true
                        Task {
                            var updated: Plan?
                            error = await live.act { updated = try await $0.revise(key, feedback: text) }
                            if let updated { plan = updated }
                            sendingFeedback = false
                            if error == nil { feedback = ""; revising = false }
                        }
                    }
                    .disabled(feedback.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || sendingFeedback)
                }
            }
        }
        .presentationDetents([.medium, .large])
    }

    private func load() async {
        guard let api = live.api else { return }
        do {
            plan = try await api.plan(key)
            error = nil
        } catch is CancellationError {
        } catch {
            self.error = error.localizedDescription
        }
    }
}

private struct PlanStatus: View {
    var status: String

    var body: some View {
        let (label, color): (String, Color) = {
            switch status {
            case "drafting": return ("Drafting", .gray)
            case "proposed": return ("Needs approval", .orange)
            case "approved": return ("Running", .green)
            case "done": return ("Done", .green)
            case "failed": return ("Failed", .red)
            case "rejected": return ("Cancelled", .gray)
            default: return (status.capitalized, .gray)
            }
        }()
        Text(label)
            .font(.caption.weight(.semibold))
            .foregroundStyle(color)
            .padding(.horizontal, 8).padding(.vertical, 3)
            .background(color.opacity(0.14), in: Capsule())
    }
}

private struct TaskRow: View {
    let index: Int
    let task: PlanTask
    let after: [String]
    @State private var open = false

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Button { withAnimation(.easeInOut(duration: 0.15)) { open.toggle() } } label: {
                HStack(alignment: .top, spacing: 10) {
                    Avatar(name: Role.label(task.role), role: task.role, size: 28, portrait: false)
                    VStack(alignment: .leading, spacing: 3) {
                        Text(task.title).font(.subheadline.weight(.medium)).foregroundStyle(Color.primary)
                        HStack(spacing: 6) {
                            Text("\(index) · \(Role.label(task.role))").font(.caption).foregroundStyle(.secondary)
                            if !after.isEmpty {
                                Text("· after \(after.joined(separator: ", "))")
                                    .font(.caption).foregroundStyle(.secondary)
                            }
                        }
                    }
                    Spacer(minLength: 0)
                    taskState
                }
            }
            .buttonStyle(.plain)
            if open {
                Text(task.prompt)
                    .font(.footnote)
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)
            }
            if let note = task.note, !note.isEmpty {
                Text(note).font(.footnote).foregroundStyle(task.status == "cancelled" ? Color.secondary : Color.red)
            }
        }
        .padding(.vertical, 4)
    }

    @ViewBuilder private var taskState: some View {
        switch task.status {
        case "running": ProgressView().controlSize(.small)
        case "done": Image(systemName: "checkmark.circle.fill").foregroundStyle(.green)
        case "failed": Image(systemName: "xmark.circle.fill").foregroundStyle(.red)
        case "cancelled": Image(systemName: "minus.circle.fill").foregroundStyle(.secondary)
        default: Image(systemName: "chevron.down").font(.caption.weight(.bold)).foregroundStyle(.tertiary)
            .rotationEffect(.degrees(open ? 180 : 0))
        }
    }
}
