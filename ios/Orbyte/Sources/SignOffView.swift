import SwiftUI

/// A finished Dev agent's changes: its own summary, the commits and files.
/// Approve them (and choose QA and Review), or send the agent back with notes.
struct SignOffView: View {
    @EnvironmentObject var live: Live
    @Environment(\.dismiss) private var dismiss
    let agentID: String
    let name: String
    let info: SignOffInfo
    let inPlan: String?
    let defaultChecks: [String]

    @State private var qa = true
    @State private var review = true
    @State private var note = ""
    @State private var busy: String?
    @State private var error: String?
    @FocusState private var typing: Bool

    var body: some View {
        NavigationStack {
            List {
                Section {
                    VStack(alignment: .leading, spacing: 6) {
                        Text(info.line).font(.subheadline.weight(.medium))
                        if info.dirty == true {
                            Label("Some of these changes are not committed yet.", systemImage: "exclamationmark.triangle.fill")
                                .font(.caption).foregroundStyle(.orange)
                        }
                    }
                }
                Section("\(name)'s summary") {
                    if let s = info.summary, !s.isEmpty {
                        MarkdownText(text: s).font(.subheadline).textSelection(.enabled)
                    } else {
                        Text("\(name) did not write a summary. The commits and files are below.")
                            .font(.subheadline).foregroundStyle(.secondary)
                    }
                }
                Section("Commits") {
                    ForEach(Array((info.commits ?? []).enumerated()), id: \.offset) { _, c in
                        Text(c).font(.caption.monospaced()).lineLimit(2)
                    }
                    if let more = info.more, more > 0 {
                        Text("and \(more) more").font(.caption).foregroundStyle(.secondary)
                    }
                }
                Section("Files") {
                    ForEach(Array((info.files ?? []).enumerated()), id: \.offset) { _, f in
                        HStack {
                            Text(f.path).font(.caption.monospaced()).lineLimit(1).truncationMode(.middle)
                            Spacer()
                            Text(f.binary == true ? "binary" : "+\(f.added) −\(f.deleted)")
                                .font(.caption.monospacedDigit()).foregroundStyle(.secondary)
                        }
                    }
                }
                Section {
                    if let plan = inPlan, !plan.isEmpty {
                        Text("Approving lets plan \(plan) carry on: its QA and Review tasks start next.")
                            .font(.footnote).foregroundStyle(.secondary)
                    } else {
                        Toggle("Then send to QA", isOn: $qa)
                        Toggle("Then send to Review", isOn: $review)
                    }
                    TextField("Note: for QA/Review when approving, or what \(name) should change", text: $note, axis: .vertical)
                        .lineLimit(2...6)
                        .focused($typing)
                } footer: {
                    if let error { Text(error).foregroundStyle(.red) }
                }
            }
            .listStyle(.insetGrouped)
            .navigationTitle("\(name) is done")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Close") { dismiss() } }
            }
            .safeAreaInset(edge: .bottom) {
                VStack(spacing: 8) {
                    Button { send("approve") } label: {
                        ZStack {
                            Text(approveTitle).opacity(busy == "approve" ? 0 : 1)
                            if busy == "approve" { ProgressView().tint(.white) }
                        }
                        .frame(maxWidth: .infinity)
                    }
                    .buttonStyle(.borderedProminent)
                    Button { send("changes") } label: {
                        ZStack {
                            Text("Ask for changes").opacity(busy == "changes" ? 0 : 1)
                            if busy == "changes" { ProgressView() }
                        }
                        .frame(maxWidth: .infinity)
                    }
                    .buttonStyle(.bordered)
                    .tint(Color(.label))
                }
                .controlSize(.large)
                .disabled(busy != nil)
                .padding(.horizontal).padding(.vertical, 10)
                .background(.bar)
            }
        }
        .onAppear {
            qa = defaultChecks.contains("qa")
            review = defaultChecks.contains("review")
        }
    }

    private var approveTitle: String {
        if let p = inPlan, !p.isEmpty { return "Approve" }
        switch (qa, review) {
        case (true, true): return "Approve, send to QA & Review"
        case (true, false): return "Approve, send to QA"
        case (false, true): return "Approve, send to Review"
        default: return "Approve, no checks"
        }
    }

    private func send(_ action: String) {
        let text = note.trimmingCharacters(in: .whitespacesAndNewlines)
        if action == "changes" && text.isEmpty {
            error = "Write what \(name) should change first."
            typing = true
            return
        }
        var to: [String] = []
        if inPlan?.isEmpty ?? true {
            if qa { to.append("qa") }
            if review { to.append("review") }
        }
        busy = action
        error = nil
        Task {
            let failure = await live.act { try await $0.signOff(agentID, action: action, send: to, note: text) }
            busy = nil
            if let failure { error = failure } else { dismiss() }
        }
    }
}
