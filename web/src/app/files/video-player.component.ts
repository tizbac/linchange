import {
  ChangeDetectionStrategy,
  Component,
  ElementRef,
  OnDestroy,
  OnInit,
  computed,
  input,
  signal,
  viewChild,
} from '@angular/core';

/**
 * VideoPlayerComponent is a self-contained HTML5 player with custom controls:
 * play/pause, a draggable seek bar that shows the buffered range, elapsed /
 * total time, volume, playback speed, fullscreen, a buffering spinner and a
 * click-to-play overlay. It streams from a src URL that supports HTTP range
 * requests, so seeking fetches only the part of the file the player needs.
 *
 * The controls auto-hide while playing and reappear on movement; keyboard
 * shortcuts work once the player has focus.
 */
@Component({
  selector: 'app-video-player',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div
      #container
      class="vp group relative overflow-hidden rounded-lg bg-black outline-none"
      tabindex="0"
      (keydown)="onKey($event)"
      (mouseenter)="revealControls()"
      (mousemove)="revealControls()"
      (mouseleave)="hideSoon()"
    >
      <video
        #video
        class="block max-h-[70vh] w-full bg-black"
        [src]="src()"
        playsinline
        preload="metadata"
        (click)="toggle()"
        (play)="onPlay()"
        (pause)="onPause()"
        (ended)="onEnded()"
        (timeupdate)="onTime()"
        (progress)="onProgress()"
        (loadedmetadata)="onMeta()"
        (durationchange)="onMeta()"
        (waiting)="waiting.set(true)"
        (playing)="onPlaying()"
        (stalled)="waiting.set(true)"
        (volumechange)="onVolume()"
        (ratechange)="onRate()"
      ></video>

      @if (waiting()) {
        <div class="pointer-events-none absolute inset-0 flex items-center justify-center">
          <div class="h-10 w-10 animate-spin rounded-full border-2 border-white/25 border-t-white"></div>
        </div>
      }

      @if (!playing() && !waiting()) {
        <button
          type="button"
          class="absolute inset-0 flex items-center justify-center bg-black/10 transition hover:bg-black/20"
          (click)="toggle()"
          aria-label="Play"
        >
          <span class="flex h-16 w-16 items-center justify-center rounded-full bg-black/60 text-white shadow-lg">
            <svg viewBox="0 0 24 24" class="ml-1 h-8 w-8" fill="currentColor" aria-hidden="true"><path d="M8 5v14l11-7z" /></svg>
          </span>
        </button>
      }

      <div
        class="absolute inset-x-0 bottom-0 bg-gradient-to-t from-black/85 via-black/40 to-transparent px-3 pb-2 pt-8 transition-opacity duration-200"
        [class.opacity-0]="playing() && !controlsVisible()"
        [class.opacity-100]="!playing() || controlsVisible()"
      >
        <div
          #seekBar
          class="group/seek relative h-1.5 cursor-pointer rounded-full bg-white/25"
          (pointerdown)="seekDown($event)"
          (pointermove)="seekMove($event)"
          (pointerup)="seekUp($event)"
          (pointercancel)="seekUp($event)"
        >
          <div class="absolute inset-y-0 left-0 rounded-full bg-white/35" [style.width.%]="bufferedPct()"></div>
          <div class="absolute inset-y-0 left-0 rounded-full bg-brand-500" [style.width.%]="playedPct()"></div>
          <div
            class="absolute top-1/2 h-3 w-3 -translate-x-1/2 -translate-y-1/2 rounded-full bg-white opacity-0 shadow transition-opacity group-hover/seek:opacity-100"
            [style.left.%]="playedPct()"
            [class.opacity-100]="seeking()"
          ></div>
        </div>

        <div class="mt-2 flex items-center gap-2 text-white">
          <button type="button" class="vp-btn" (click)="toggle()" [attr.aria-label]="playing() ? 'Pause' : 'Play'">
            @if (playing()) {
              <svg viewBox="0 0 24 24" class="h-5 w-5" fill="currentColor" aria-hidden="true"><path d="M6 5h4v14H6zm8 0h4v14h-4z" /></svg>
            } @else {
              <svg viewBox="0 0 24 24" class="h-5 w-5" fill="currentColor" aria-hidden="true"><path d="M8 5v14l11-7z" /></svg>
            }
          </button>

          <button type="button" class="vp-btn" (click)="toggleMute()" [attr.aria-label]="muted() || volume() === 0 ? 'Unmute' : 'Mute'">
            @if (muted() || volume() === 0) {
              <svg viewBox="0 0 24 24" class="h-5 w-5" fill="currentColor" aria-hidden="true"><path d="M16.5 12A4.5 4.5 0 0 0 14 7.97v2.21l2.45 2.45c.03-.2.05-.41.05-.63zm2.5 0c0 .94-.2 1.82-.54 2.64l1.51 1.51A8.8 8.8 0 0 0 21 12c0-4.28-2.99-7.86-7-8.77v2.06c2.89.86 5 3.54 5 6.71zM4.27 3L3 4.27 7.73 9H3v6h4l5 5v-6.73l4.25 4.25c-.67.52-1.42.93-2.25 1.18v2.06a8.99 8.99 0 0 0 3.69-1.81L19.73 21 21 19.73l-9-9L4.27 3zM12 4L9.91 6.09 12 8.18V4z" /></svg>
            } @else {
              <svg viewBox="0 0 24 24" class="h-5 w-5" fill="currentColor" aria-hidden="true"><path d="M3 9v6h4l5 5V4L7 9H3zm13.5 3a4.5 4.5 0 0 0-2.5-4.03v8.05A4.5 4.5 0 0 0 16.5 12zM14 3.23v2.06c2.89.86 5 3.54 5 6.71s-2.11 5.85-5 6.71v2.06c4.01-.91 7-4.49 7-8.77s-2.99-7.86-7-8.77z" /></svg>
            }
          </button>

          <input
            type="range"
            class="h-1 w-20 cursor-pointer accent-white"
            min="0"
            max="1"
            step="0.05"
            [value]="muted() ? 0 : volume()"
            (input)="setVolume($event)"
            aria-label="Volume"
          />

          <span class="ml-1 text-xs tabular-nums text-white/90">{{ fmt(currentTime()) }} / {{ fmt(duration()) }}</span>

          <span class="flex-1"></span>

          <select
            class="rounded bg-black/40 px-1.5 py-0.5 text-xs text-white outline-none"
            [value]="rate()"
            (change)="setRate($event)"
            aria-label="Playback speed"
          >
            <option value="0.5">0.5&times;</option>
            <option value="0.75">0.75&times;</option>
            <option value="1">1&times;</option>
            <option value="1.25">1.25&times;</option>
            <option value="1.5">1.5&times;</option>
            <option value="2">2&times;</option>
          </select>

          <button type="button" class="vp-btn" (click)="toggleFullscreen()" [attr.aria-label]="fullscreen() ? 'Exit full screen' : 'Full screen'">
            @if (fullscreen()) {
              <svg viewBox="0 0 24 24" class="h-5 w-5" fill="currentColor" aria-hidden="true"><path d="M5 16h3v3h2v-5H5v2zm3-8H5v2h5V5H8v3zm6 11h2v-3h3v-2h-5v5zm2-11V5h-2v5h5V8h-3z" /></svg>
            } @else {
              <svg viewBox="0 0 24 24" class="h-5 w-5" fill="currentColor" aria-hidden="true"><path d="M7 14H5v5h5v-2H7v-3zm-2-4h2V7h3V5H5v5zm12 7h-3v2h5v-5h-2v3zM14 5v2h3v3h2V5h-5z" /></svg>
            }
          </button>
        </div>
      </div>
    </div>
  `,
  styles: [
    `
      .vp-btn {
        display: flex;
        height: 2rem;
        width: 2rem;
        align-items: center;
        justify-content: center;
        border-radius: 0.25rem;
        color: rgb(255 255 255 / 0.9);
        transition: background-color 150ms ease, color 150ms ease;
      }
      .vp-btn:hover {
        background-color: rgb(255 255 255 / 0.15);
        color: #fff;
      }
      .vp:focus-visible {
        outline: 2px solid #4257f5;
        outline-offset: 2px;
      }
    `,
  ],
})
export class VideoPlayerComponent implements OnInit, OnDestroy {
  /** The media URL to play; expected to support HTTP range requests. */
  readonly src = input.required<string>();

  private readonly videoRef = viewChild.required<ElementRef<HTMLVideoElement>>('video');
  private readonly containerRef = viewChild.required<ElementRef<HTMLDivElement>>('container');
  private readonly seekRef = viewChild<ElementRef<HTMLDivElement>>('seekBar');

  protected readonly playing = signal(false);
  protected readonly waiting = signal(false);
  protected readonly currentTime = signal(0);
  protected readonly duration = signal(0);
  protected readonly bufferedEnd = signal(0);
  protected readonly volume = signal(1);
  protected readonly muted = signal(false);
  protected readonly rate = signal(1);
  protected readonly fullscreen = signal(false);
  protected readonly controlsVisible = signal(true);
  protected readonly seeking = signal(false);

  protected readonly playedPct = computed(() =>
    this.duration() > 0 ? Math.min(100, (this.currentTime() / this.duration()) * 100) : 0,
  );
  protected readonly bufferedPct = computed(() =>
    this.duration() > 0 ? Math.min(100, (this.bufferedEnd() / this.duration()) * 100) : 0,
  );

  private hideTimer: ReturnType<typeof setTimeout> | null = null;

  ngOnInit(): void {
    document.addEventListener('fullscreenchange', this.onFullscreenChange);
  }

  ngOnDestroy(): void {
    document.removeEventListener('fullscreenchange', this.onFullscreenChange);
    this.clearHide();
    const v = this.videoRef()?.nativeElement;
    if (v) {
      v.pause();
    }
  }

  private readonly onFullscreenChange = (): void => {
    this.fullscreen.set(!!document.fullscreenElement);
  };

  private video(): HTMLVideoElement {
    return this.videoRef().nativeElement;
  }

  protected toggle(): void {
    const v = this.video();
    this.containerRef().nativeElement.focus({ preventScroll: true });
    if (v.paused) {
      const p = v.play();
      // A rejected play() is usually an autoplay policy refusal; leave the UI on
      // the paused overlay rather than throwing.
      if (p) {
        p.catch(() => this.playing.set(false));
      }
    } else {
      v.pause();
    }
  }

  protected onPlay(): void {
    this.playing.set(true);
    this.scheduleHide();
  }

  protected onPlaying(): void {
    this.waiting.set(false);
    this.playing.set(true);
    this.scheduleHide();
  }

  protected onPause(): void {
    this.playing.set(false);
    this.controlsVisible.set(true);
    this.clearHide();
  }

  protected onEnded(): void {
    this.playing.set(false);
    this.controlsVisible.set(true);
    this.clearHide();
  }

  protected onMeta(): void {
    const v = this.video();
    if (isFinite(v.duration)) {
      this.duration.set(v.duration);
    }
    this.onVolume();
    this.onRate();
  }

  protected onTime(): void {
    this.currentTime.set(this.video().currentTime);
  }

  protected onProgress(): void {
    const v = this.video();
    if (!v.buffered.length) {
      return;
    }
    // The buffered range that contains (or precedes) the playhead is the one the
    // player can actually seek into without rebuffering.
    let end = 0;
    for (let i = 0; i < v.buffered.length; i++) {
      if (v.buffered.start(i) <= v.currentTime + 0.1) {
        end = Math.max(end, v.buffered.end(i));
      }
    }
    this.bufferedEnd.set(end || v.buffered.end(v.buffered.length - 1));
  }

  protected onVolume(): void {
    const v = this.video();
    this.volume.set(v.volume);
    this.muted.set(v.muted);
  }

  protected onRate(): void {
    this.rate.set(this.video().playbackRate);
  }

  protected setVolume(event: Event): void {
    const v = this.video();
    v.volume = Number((event.target as HTMLInputElement).value);
    if (v.volume > 0) {
      v.muted = false;
    }
  }

  protected toggleMute(): void {
    const v = this.video();
    v.muted = !v.muted;
    if (!v.muted && v.volume === 0) {
      v.volume = 0.5;
    }
  }

  protected setRate(event: Event): void {
    this.video().playbackRate = Number((event.target as HTMLSelectElement).value);
  }

  protected toggleFullscreen(): void {
    const el = this.containerRef().nativeElement;
    if (document.fullscreenElement) {
      void document.exitFullscreen();
    } else if (el.requestFullscreen) {
      void el.requestFullscreen();
    }
  }

  protected seekDown(event: PointerEvent): void {
    const el = event.currentTarget as HTMLElement;
    el.setPointerCapture(event.pointerId);
    this.seeking.set(true);
    this.seekTo(event.clientX);
  }

  protected seekMove(event: PointerEvent): void {
    if (this.seeking()) {
      this.seekTo(event.clientX);
    }
  }

  protected seekUp(event: PointerEvent): void {
    const el = event.currentTarget as HTMLElement;
    if (el.hasPointerCapture(event.pointerId)) {
      el.releasePointerCapture(event.pointerId);
    }
    this.seeking.set(false);
  }

  private seekTo(clientX: number): void {
    const bar = this.seekRef()?.nativeElement;
    const v = this.video();
    if (!bar || !isFinite(v.duration) || v.duration <= 0) {
      return;
    }
    const rect = bar.getBoundingClientRect();
    const frac = Math.min(1, Math.max(0, (clientX - rect.left) / rect.width));
    v.currentTime = frac * v.duration;
    this.currentTime.set(v.currentTime);
  }

  protected onKey(event: KeyboardEvent): void {
    const v = this.video();
    switch (event.key) {
      case ' ':
      case 'k':
        event.preventDefault();
        this.toggle();
        break;
      case 'ArrowRight':
        event.preventDefault();
        v.currentTime = Math.min(v.duration || 0, v.currentTime + 5);
        break;
      case 'ArrowLeft':
        event.preventDefault();
        v.currentTime = Math.max(0, v.currentTime - 5);
        break;
      case 'ArrowUp':
        event.preventDefault();
        v.volume = Math.min(1, v.volume + 0.05);
        v.muted = false;
        break;
      case 'ArrowDown':
        event.preventDefault();
        v.volume = Math.max(0, v.volume - 0.05);
        break;
      case 'm':
        event.preventDefault();
        this.toggleMute();
        break;
      case 'f':
        event.preventDefault();
        this.toggleFullscreen();
        break;
      case '0':
        event.preventDefault();
        v.currentTime = 0;
        break;
      default:
        break;
    }
  }

  private revealControls(): void {
    this.controlsVisible.set(true);
    this.scheduleHide();
  }

  private hideSoon(): void {
    this.scheduleHide();
  }

  private scheduleHide(): void {
    this.clearHide();
    if (!this.playing()) {
      this.controlsVisible.set(true);
      return;
    }
    this.hideTimer = setTimeout(() => this.controlsVisible.set(false), 2500);
  }

  private clearHide(): void {
    if (this.hideTimer) {
      clearTimeout(this.hideTimer);
      this.hideTimer = null;
    }
  }

  protected fmt(seconds: number): string {
    if (!isFinite(seconds) || seconds < 0) {
      return '0:00';
    }
    const total = Math.floor(seconds);
    const h = Math.floor(total / 3600);
    const m = Math.floor((total % 3600) / 60);
    const s = total % 60;
    const pad = (n: number): string => n.toString().padStart(2, '0');
    return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${m}:${pad(s)}`;
  }
}