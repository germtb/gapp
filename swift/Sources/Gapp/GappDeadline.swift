import Foundation

/// Runs `operation` under a hard wall-clock deadline (`seconds`) and caller cancellation.
/// Settles the caller immediately even when `operation` awaits a non-cooperative callback/continuation,
/// cancels `operation`, and ignores late completions.
func gappWithDeadline<T: Sendable>(
    _ seconds: TimeInterval,
    operation: @escaping @Sendable () async throws -> T
) async throws -> T {
    try Task.checkCancellation()
    let gate = DeadlineGate<T>()

    return try await withTaskCancellationHandler {
        try await withCheckedThrowingContinuation { continuation in
            gate.install(continuation)

            let opTask = Task {
                do {
                    let value = try await operation()
                    gate.finish(.success(value))
                } catch {
                    gate.finish(.failure(error))
                }
            }

            let timerTask: Task<Void, Never>? = seconds > 0 ? Task {
                let ns = UInt64(max(1, seconds * 1_000_000_000))
                try? await Task.sleep(nanoseconds: ns)
                if !Task.isCancelled {
                    gate.finish(.failure(URLError(.timedOut)))
                }
            } : nil

            gate.attach(opTask: opTask, timerTask: timerTask)
        }
    } onCancel: {
        gate.finish(.failure(CancellationError()))
    }
}

private final class DeadlineGate<T: Sendable>: @unchecked Sendable {
    private let lock = NSLock()
    private var continuation: CheckedContinuation<T, Error>?
    private var opTask: Task<Void, Never>?
    private var timerTask: Task<Void, Never>?
    private var settled = false
    private var earlyResult: Result<T, Error>?

    func install(_ cont: CheckedContinuation<T, Error>) {
        lock.lock()
        if let early = earlyResult {
            earlyResult = nil
            settled = true
            lock.unlock()
            cont.resume(with: early)
            return
        }
        continuation = cont
        lock.unlock()
    }

    func attach(opTask: Task<Void, Never>, timerTask: Task<Void, Never>?) {
        lock.lock()
        if settled {
            lock.unlock()
            opTask.cancel()
            timerTask?.cancel()
            return
        }
        self.opTask = opTask
        self.timerTask = timerTask
        lock.unlock()
    }

    func finish(_ result: Result<T, Error>) {
        lock.lock()
        if settled {
            lock.unlock()
            return
        }
        settled = true
        let cont = continuation
        continuation = nil
        let op = opTask
        opTask = nil
        let timer = timerTask
        timerTask = nil
        if cont == nil {
            earlyResult = result
        }
        lock.unlock()

        op?.cancel()
        timer?.cancel()
        cont?.resume(with: result)
    }
}
