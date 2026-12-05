#[derive(Debug, Clone, PartialEq)]
enum State {
    Idle,
    Running { speed: u32 },
    Paused(u32),
    Done,
}

#[derive(Debug)]
enum Event { Start(u32), Pause, Resume, Stop, Tick }

impl State {
    fn on(self, ev: &Event) -> State {
        match (self, ev) {
            (State::Idle, Event::Start(s)) => State::Running { speed: *s },
            (State::Running { speed }, Event::Pause) => State::Paused(speed),
            (State::Running { speed }, Event::Tick) => State::Running { speed: speed + 1 },
            (State::Paused(s), Event::Resume) => State::Running { speed: s },
            (_, Event::Stop) => State::Done,
            (s, _) => s,
        }
    }
}

fn main() {
    let events = [Event::Tick, Event::Start(3), Event::Tick, Event::Tick, Event::Pause, Event::Tick, Event::Resume, Event::Stop, Event::Start(1)];
    let mut st = State::Idle;
    for e in events.iter() {
        let next = st.clone().on(e);
        println!("{:?} --{:?}--> {:?}", st, e, next);
        st = next;
    }
    println!("{}", st == State::Done);
}
