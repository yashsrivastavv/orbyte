import AVFoundation
import SwiftUI
import UIKit

/// A camera view that reports the first QR code it sees.
struct QRScanner: UIViewControllerRepresentable {
    var onCode: (String) -> Void
    var onError: (String) -> Void

    func makeUIViewController(context: Context) -> ScannerController {
        let vc = ScannerController()
        vc.onCode = onCode
        vc.onError = onError
        return vc
    }

    func updateUIViewController(_ vc: ScannerController, context: Context) {}
}

final class ScannerController: UIViewController, AVCaptureMetadataOutputObjectsDelegate {
    var onCode: ((String) -> Void)?
    var onError: ((String) -> Void)?
    private let session = AVCaptureSession()
    private var preview: AVCaptureVideoPreviewLayer?
    private var done = false

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .black
        switch AVCaptureDevice.authorizationStatus(for: .video) {
        case .authorized:
            configure()
        case .notDetermined:
            AVCaptureDevice.requestAccess(for: .video) { ok in
                DispatchQueue.main.async {
                    if ok { self.configure() } else { self.fail("ORBYTE needs the camera to scan the pairing code. Allow it in Settings › ORBYTE, or paste the link instead.") }
                }
            }
        default:
            fail("Camera access is off for ORBYTE. Turn it on in Settings › ORBYTE, or paste the pairing link instead.")
        }
    }

    private func configure() {
        guard let device = AVCaptureDevice.default(for: .video),
              let input = try? AVCaptureDeviceInput(device: device),
              session.canAddInput(input) else {
            fail("No camera is available. Paste the pairing link instead.")
            return
        }
        session.addInput(input)
        let output = AVCaptureMetadataOutput()
        guard session.canAddOutput(output) else { return }
        session.addOutput(output)
        output.setMetadataObjectsDelegate(self, queue: .main)
        output.metadataObjectTypes = [.qr]
        let layer = AVCaptureVideoPreviewLayer(session: session)
        layer.videoGravity = .resizeAspectFill
        layer.frame = view.bounds
        view.layer.addSublayer(layer)
        preview = layer
        DispatchQueue.global(qos: .userInitiated).async { self.session.startRunning() }
    }

    // Reported after the current SwiftUI update, never during it.
    private func fail(_ message: String) {
        DispatchQueue.main.async { self.onError?(message) }
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        preview?.frame = view.bounds
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        if session.isRunning { session.stopRunning() }
    }

    func metadataOutput(_ output: AVCaptureMetadataOutput, didOutput objects: [AVMetadataObject], from connection: AVCaptureConnection) {
        guard !done, let code = objects.compactMap({ $0 as? AVMetadataMachineReadableCodeObject }).first?.stringValue else { return }
        done = true
        UINotificationFeedbackGenerator().notificationOccurred(.success)
        session.stopRunning()
        onCode?(code)
    }

    /// Lets the sheet scan again after a code that did not pair.
    func resume() {
        done = false
        DispatchQueue.global(qos: .userInitiated).async { self.session.startRunning() }
    }
}

/// Scan (or paste) a pairing link and pair.
struct PairSheet: View {
    @EnvironmentObject var store: HostStore
    @Environment(\.dismiss) private var dismiss
    var onPaired: (Host) -> Void

    @State private var pasted = ""
    @State private var error: String?
    @State private var working = false
    @State private var scanKey = UUID() // a new key restarts the scanner

    var body: some View {
        NavigationStack {
            VStack(spacing: 16) {
                ZStack {
                    if Demo.on {
                        DemoCamera()
                    } else {
                        QRScanner(onCode: handle, onError: { error = $0 })
                            .id(scanKey)
                    }
                    RoundedRectangle(cornerRadius: 20)
                        .strokeBorder(.white.opacity(0.85), lineWidth: 3)
                        .frame(width: 230, height: 230)
                        .accessibilityHidden(true)
                    if working { ProgressView().controlSize(.large).tint(.white) }
                }
                .frame(maxWidth: .infinity)
                .frame(height: 340)
                .clipShape(RoundedRectangle(cornerRadius: 16))

                Text("On your computer, open ORBYTE › Settings › Phone, press **Turn on and pair**, and point the camera at the QR code.")
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)

                if let error {
                    Text(error).font(.subheadline).foregroundStyle(.red)
                        .fixedSize(horizontal: false, vertical: true)
                }

                HStack {
                    TextField("Or paste the pairing link", text: $pasted)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .keyboardType(.URL)
                        .textFieldStyle(.roundedBorder)
                    Button("Pair") { handle(pasted) }
                        .buttonStyle(.borderedProminent)
                        .disabled(pasted.isEmpty || working)
                }
                Spacer()
            }
            .padding()
            .navigationTitle("Pair with a computer")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Cancel") { dismiss() } }
            }
        }
    }

    private func handle(_ text: String) {
        guard let link = Pairing.link(from: text) else {
            error = Pairing.Failure.notALink.localizedDescription
            scanKey = UUID()
            return
        }
        working = true
        error = nil
        Task {
            do {
                let host = try await Pairing.pair(link, store: store)
                working = false
                onPaired(host)
            } catch {
                working = false
                self.error = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
                scanKey = UUID()
            }
        }
    }
}
