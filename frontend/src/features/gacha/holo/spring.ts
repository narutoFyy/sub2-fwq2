/** 阻尼弹簧：卡片倾斜、翻面、抬起都用它，松手后会带一点点回弹再停稳。 */
export interface Spring {
  value: number
  velocity: number
  target: number
  stiffness: number
  damping: number
}

export function createSpring(value: number, stiffness: number, damping: number): Spring {
  return { value, velocity: 0, target: value, stiffness, damping }
}

/** 半隐式欧拉积分；dt 以秒计，过长的帧拆成小步，切回标签页时不会飞出去 */
export function stepSpring(spring: Spring, dt: number): void {
  let remaining = Math.min(dt, 0.1)
  while (remaining > 0) {
    const h = Math.min(remaining, 1 / 120)
    const accel = -spring.stiffness * (spring.value - spring.target) - spring.damping * spring.velocity
    spring.velocity += accel * h
    spring.value += spring.velocity * h
    remaining -= h
  }
}

export function isSettled(spring: Spring, epsilon = 0.001): boolean {
  return Math.abs(spring.value - spring.target) < epsilon && Math.abs(spring.velocity) < epsilon * 10
}

export function snapSpring(spring: Spring, value = spring.target): void {
  spring.value = value
  spring.target = value
  spring.velocity = 0
}
