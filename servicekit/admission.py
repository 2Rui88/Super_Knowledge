"""Admission to a service's worker threads.

At most `workers` requests run at the same time. A few more may wait; beyond that the service
answers busy right away, so a burst piles up in the caller's queue where it can be retried with
backoff instead of inside this process.
"""
import threading
import time


class Admission:
    def __init__(self, workers, waiting, wait_seconds, clock=time.monotonic):
        self.workers = workers
        self.waiting = waiting
        self.wait_seconds = wait_seconds
        self._clock = clock
        self._condition = threading.Condition()
        self._active = 0
        self._queued = 0

    def acquire(self):
        """Take a worker slot, waiting while a place in the queue is free. False means busy."""
        with self._condition:
            if self._active >= self.workers and self._queued >= self.waiting:
                return False
            self._queued += 1
            deadline = self._clock() + self.wait_seconds
            try:
                while self._active >= self.workers:
                    remaining = deadline - self._clock()
                    if remaining <= 0:
                        return False
                    self._condition.wait(remaining)
                self._active += 1
                return True
            finally:
                self._queued -= 1

    def release(self):
        with self._condition:
            self._active -= 1
            self._condition.notify_all()
