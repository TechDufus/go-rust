// std::sync::LockResult in a user signature is Result<Guard, PoisonError<Guard>>,
// the type RwLock::read / write return (crossbeam-utils ShardedLock).
use std::sync::{LockResult, RwLock, RwLockReadGuard, RwLockWriteGuard};

struct Sharded<T> {
    inner: RwLock<T>,
}

impl<T> Sharded<T> {
    fn new(v: T) -> Self {
        Sharded { inner: RwLock::new(v) }
    }
    fn read(&self) -> LockResult<RwLockReadGuard<'_, T>> {
        self.inner.read()
    }
    fn write(&self) -> LockResult<RwLockWriteGuard<'_, T>> {
        self.inner.write()
    }
}

fn main() {
    let lock = Sharded::new(vec![1, 2]);
    lock.write().unwrap().push(3);
    println!("{:?}", *lock.read().unwrap());
}
