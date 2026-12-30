# Speech-to-Text Benchmark Guide

This document describes how to run ASR (Automatic Speech Recognition) benchmarks for the `gleann-plugin-sound` project. The results in section 1 were measured with the whisper.cpp and ONNX engines of versions up to 1.5, which no longer exist; they are kept as a record. Measurements with today's backends are in the README ("Meeting pipeline", "Accuracy on real speech").

---

## 1. Benchmark Results

Tests were performed on an Intel CPU (CPU-only, no GPU acceleration) using 4 intra-op CPU threads.

### Dataset: Google FLEURS Turkish (tr_tr) Validation Split
- **Samples**: 30 audio clips (16kHz, 16-bit Mono WAV, averaging 5-15 seconds per clip).
- **Ground Truth**: Human-verified manual transcriptions.

| Model / Backend | Parameters | Quantization / Format | Average RTF (Real-Time Factor) | Word Error Rate (WER) | Character Error Rate (CER) |
| :--- | :---: | :---: | :---: | :---: | :---: |
| **Nemotron-3.5-ASR (ONNX)** | 600M | **INT4** | **0.23x** (4.3x faster than real-time) | **15.32%** | **3.93%** |
| **Whisper Small (Whisper.cpp)** | 244M | FP32 / GGML | 0.45x (2.2x faster than real-time) | 19.43% | 4.89% |
| **Whisper Large-v3-Turbo** | 809M | FP32 / GGML | 1.95x (Slower than real-time) | ~25.0% | — |

### Key Findings
1. **Accuracy**: **Nemotron-3.5-ASR (INT4)** achieves a significantly lower Word Error Rate (15.32% vs 19.43%) than Whisper Small on Turkish speech, despite being quantized to 4-bit.
2. **Speed & Latency**: Nemotron is twice as fast as Whisper Small (RTF 0.23x vs 0.45x) on CPU due to optimized ONNX Runtime execution and quantized operations.
3. **Resource Efficiency**: Int4 quantization reduces memory footprint and computational requirements, making Nemotron the optimal single-model choice for edge dictation.

---

## 2. How to Run Benchmarks

The benchmark suite consists of two main tools located in `test/benchmark/`:
1. **`youtube_dataset_builder.py`**: Downloads any YouTube video and splits it into short, timestamped audio chunks based on manual subtitles.
2. **`evaluate_dataset.go`**: Iterates over a dataset folder, runs transcription, and calculates WER/CER against ground truth jsonl files.

### Step 1: Generate a Dataset

#### Option A: Download a YouTube Video
Find a video (e.g. a TEDx Talk) that has **manual** (human-uploaded) subtitles enabled. Run the dataset builder:
```bash
python3 test/benchmark/youtube_dataset_builder.py "YOUTUBE_VIDEO_URL" --lang tr --outdir test/testdata/youtube
```
This downloads the audio, parses the subtitles, slices the audio into chunks, and saves them under `test/testdata/youtube/<video_id>/`.

#### Option B: Use Custom WAV Files
Put your `.wav` files (16kHz mono) in a folder, and create a corresponding `.jsonl` file for each audio file with the same name.
The JSONL format must be:
```json
{"text": "your ground truth transcription here"}
```

---

### Step 2: Run the Evaluation Tool

The tool takes a backend and a model. A local model is a GGUF file and needs the `gleann-asr-helper` sidecar
(`make asr-helper`):

```bash
go run test/benchmark/evaluate_dataset.go \
  tc \
  ~/.gleann/models/whisper-small-Q8_0.gguf \
  --dir test/testdata/fleurs_tr
```

---

## 3. Changing the Target Language

By default, `evaluate_dataset.go` runs speech recognition in Turkish (`tr`). If you want to evaluate an English dataset, open `test/benchmark/evaluate_dataset.go` and change:
```go
engine.SetLanguage("tr")
```
to:
```go
engine.SetLanguage("en")
```
