#[derive(Clone, Copy, PartialEq)]
enum Cell { Dead, Alive }

struct Grid { w: usize, h: usize, cells: Vec<Cell> }

impl Grid {
    fn new(w: usize, h: usize) -> Grid { Grid { w, h, cells: vec![Cell::Dead; w * h] } }
    fn set(&mut self, x: usize, y: usize) { self.cells[y * self.w + x] = Cell::Alive; }
    fn alive_neighbors(&self, x: usize, y: usize) -> usize {
        let mut n = 0;
        for dy in [-1i32, 0, 1] {
            for dx in [-1i32, 0, 1] {
                if dx == 0 && dy == 0 { continue; }
                let nx = (x as i32 + dx + self.w as i32) % self.w as i32;
                let ny = (y as i32 + dy + self.h as i32) % self.h as i32;
                if self.cells[ny as usize * self.w + nx as usize] == Cell::Alive { n += 1; }
            }
        }
        n
    }
    fn step(&self) -> Grid {
        let mut next = Grid::new(self.w, self.h);
        for y in 0..self.h {
            for x in 0..self.w {
                let n = self.alive_neighbors(x, y);
                let alive = self.cells[y * self.w + x] == Cell::Alive;
                if (alive && (n == 2 || n == 3)) || (!alive && n == 3) {
                    next.set(x, y);
                }
            }
        }
        next
    }
    fn render(&self) -> String {
        let mut s = String::new();
        for y in 0..self.h {
            for x in 0..self.w {
                s.push(if self.cells[y * self.w + x] == Cell::Alive { '#' } else { '.' });
            }
            s.push('\n');
        }
        s
    }
}

fn main() {
    let mut g = Grid::new(8, 6);
    g.set(1, 0);
    g.set(2, 1);
    g.set(0, 2);
    g.set(1, 2);
    g.set(2, 2);
    for gen in 0..4 {
        println!("gen {}", gen);
        print!("{}", g.render());
        g = g.step();
    }
}
