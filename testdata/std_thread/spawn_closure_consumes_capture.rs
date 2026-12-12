// A non-`move` closure whose body calls a by-value `self` method on a captured
// local (`b.spawn(|| t.run())`, rayon-core's DefaultSpawn) captures it by move:
// each thread gets its own value, not a reference into the spawning frame.
use std::sync::{Arc, Mutex};
use std::thread;

struct TB {
    index: usize,
    name: String,
    log: Arc<Mutex<Vec<String>>>,
}

impl TB {
    fn run(self) {
        thread::sleep(std::time::Duration::from_millis(20));
        self.log.lock().unwrap().push(format!("{} {}", self.index, self.name));
    }
}

fn spawn(b: thread::Builder, t: TB) -> std::io::Result<thread::JoinHandle<()>> {
    b.spawn(|| t.run())
}

fn main() {
    let log = Arc::new(Mutex::new(Vec::new()));
    let mut hs = Vec::new();
    for (index, name) in ["a", "b", "c"].iter().enumerate() {
        let t = TB { index, name: name.to_string(), log: log.clone() };
        hs.push(spawn(thread::Builder::new(), t).unwrap());
    }
    for h in hs {
        h.join().unwrap();
    }
    let mut v = log.lock().unwrap().clone();
    v.sort();
    println!("{:?}", v);
}
