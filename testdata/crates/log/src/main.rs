use log::{Level, LevelFilter, Log, Metadata, Record};
use std::sync::Mutex;

struct Collect {
    lines: Mutex<Vec<String>>,
}

impl Log for Collect {
    fn enabled(&self, m: &Metadata) -> bool {
        m.level() <= Level::Info
    }
    fn log(&self, r: &Record) {
        if self.enabled(r.metadata()) {
            self.lines.lock().unwrap().push(format!("{} {}: {}", r.level(), r.target(), r.args()));
        }
    }
    fn flush(&self) {}
}

static LOGGER: Collect = Collect { lines: Mutex::new(Vec::new()) };

fn main() {
    log::set_logger(&LOGGER).unwrap();
    log::set_max_level(LevelFilter::Debug);
    log::info!("starting {}", 1);
    log::debug!("hidden by enabled");
    log::warn!(target: "net", "slow {}ms", 30);
    log::trace!("filtered by max level");
    log::error!("bad");
    println!("{:?} {}", log::max_level(), log::log_enabled!(Level::Trace));
    for l in LOGGER.lines.lock().unwrap().iter() {
        println!("{}", l);
    }
    println!("{:?} {}", "WARN".parse::<Level>(), Level::Error < Level::Warn);
}
