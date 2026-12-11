"""Export and load the FP32 transformer used by the bundled GLiNER2 detector."""

import argparse
from pathlib import Path

import torch
from gliner2 import AutoExtractor


def enable_onnx_encoder(model, model_path: str, threads: int) -> None:
    try:
        import onnxruntime as ort
    except ImportError as error:
        raise RuntimeError("Rebuild the detector image with GLINER_ENCODER_BACKEND=onnx") from error

    path = Path(model_path) / "encoder.onnx"
    if not path.is_file():
        raise RuntimeError(f"Missing ONNX encoder at {path}. Rebuild or supply the matching FP32 graph.")

    options = ort.SessionOptions()
    options.intra_op_num_threads = threads
    options.inter_op_num_threads = 1
    options.execution_mode = ort.ExecutionMode.ORT_SEQUENTIAL
    options.graph_optimization_level = ort.GraphOptimizationLevel.ORT_ENABLE_ALL
    options.add_session_config_entry("session.intra_op.allow_spinning", "0")
    session = ort.InferenceSession(str(path), sess_options=options, providers=["CPUExecutionProvider"])
    encode_tokens = model.encode_tokens

    def encode(batch, hidden_states=None):
        if hidden_states is not None:
            return encode_tokens(batch, hidden_states)
        output, = session.run(
            ["last_hidden_state"],
            {
                "input_ids": batch.input_ids.to(torch.int64).contiguous().numpy(),
                "attention_mask": batch.attention_mask.to(torch.int64).contiguous().numpy(),
            },
        )
        return torch.from_numpy(output)

    model.encode_tokens = encode
    # The unchanged PyTorch span heads no longer need the PyTorch encoder weights.
    model.encoder = None


class EncoderGraph(torch.nn.Module):
    def __init__(self, encoder):
        super().__init__()
        self.encoder = encoder

    def forward(self, input_ids, attention_mask):
        return self.encoder(input_ids=input_ids, attention_mask=attention_mask).last_hidden_state


def export_encoder(model_path: str) -> None:
    torch.set_num_threads(4)
    model = AutoExtractor.from_pretrained(model_path, map_location="cpu").eval()
    encoder = EncoderGraph(model.encoder.float()).eval()

    input_ids = torch.arange(256, dtype=torch.long).reshape(2, 128)
    attention_mask = torch.ones_like(input_ids)
    attention_mask[0, 96:] = 0
    with torch.inference_mode():
        torch.onnx.export(
            encoder,
            (input_ids, attention_mask),
            str(Path(model_path) / "encoder.onnx"),
            opset_version=17,
            dynamo=False,
            input_names=["input_ids", "attention_mask"],
            output_names=["last_hidden_state"],
            dynamic_axes={
                name: {0: "batch", 1: "sequence"}
                for name in ("input_ids", "attention_mask", "last_hidden_state")
            },
        )


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description="Export the detector's FP32 encoder.")
    parser.add_argument("model_path")
    export_encoder(parser.parse_args().model_path)
