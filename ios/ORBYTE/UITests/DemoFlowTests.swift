import XCTest

/// Drives the demo for the screen recording and a few screenshots that need
/// a tap (the computer switcher). Run by .github/workflows/media.yml.
final class DemoFlowTests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func launch(_ args: [String]) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchArguments = ["-demo"] + args
        app.launch()
        return app
    }

    private func pause(_ seconds: Double) { Thread.sleep(forTimeInterval: seconds) }

    private func shot(_ name: String) {
        let a = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
    }

    /// A permission request arrives, you allow it, then approve Core's plan.
    func testFlow() {
        let app = launch(["-flow", "-few"])
        let allow = app.buttons["Allow"]
        XCTAssertTrue(allow.waitForExistence(timeout: 20))
        pause(2.2)
        allow.tap()
        pause(2.2)
        let review = app.buttons["Review plan"]
        XCTAssertTrue(review.waitForExistence(timeout: 10))
        review.tap()
        pause(2.8)
        let approve = app.buttons["Approve and start"]
        XCTAssertTrue(approve.waitForExistence(timeout: 10))
        approve.tap()
        pause(2.8)
        app.navigationBars.buttons.element(boundBy: 0).tap()
        pause(2.0)
        app.tabBars.buttons["Crew"].tap()
        pause(3.0)
    }

    /// Settings › Computers and the switcher menu with three computers.
    func testComputers() {
        let app = launch(["-few"])
        let switcher = app.buttons["Computer: Yash's MacBook Pro"]
        XCTAssertTrue(switcher.waitForExistence(timeout: 20))
        pause(2)
        switcher.tap()
        pause(1.5)
        shot("computers-menu")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.85, dy: 0.06)).tap() // close the menu
        pause(0.5)
        app.tabBars.buttons["Settings"].tap()
        pause(1.5)
        shot("computers-settings")
    }
}
