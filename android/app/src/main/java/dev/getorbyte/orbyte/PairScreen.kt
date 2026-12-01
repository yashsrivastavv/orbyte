package dev.getorbyte.orbyte

import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.activity.compose.rememberLauncherForActivityResult
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions
import kotlinx.coroutines.launch

/**
 * Pair with a computer: scan the QR code in Orbyte › Settings › Phone, or
 * paste its link. The computer's phone app must be on and reachable (same
 * Wi-Fi, or Tailscale).
 */
@Composable
fun PairScreen(live: Live, link: String?, canCancel: Boolean, done: () -> Unit) {
    val scope = rememberCoroutineScope()
    var pasted by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    var failure by remember { mutableStateOf<String?>(null) }

    fun pair(text: String) {
        val l = Pairing.link(text)
        if (l == null) {
            failure = "That isn't an Orbyte pairing code. Scan the QR code in Orbyte › Settings › Phone on your computer."
            return
        }
        busy = true
        failure = null
        scope.launch {
            try {
                val host = Pairing.pair(l, live.store)
                live.reloadHosts()
                live.choose(host)
                done()
            } catch (e: Exception) {
                failure = e.message
            }
            busy = false
        }
    }

    val scan = rememberLauncherForActivityResult(ScanContract()) { r ->
        r.contents?.let { pair(it) }
    }
    LaunchedEffect(link) { link?.let { pair(it) } }

    Column(
        Modifier
            .fillMaxSize()
            .statusBarsPadding()
            .navigationBarsPadding()
            .imePadding()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 28.dp, vertical = 24.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Spacer(Modifier.height(32.dp))
        Image(painterResource(R.drawable.ic_mark), contentDescription = null, modifier = Modifier.size(96.dp))
        Text("Orbyte", style = MaterialTheme.typography.headlineLarge, fontWeight = FontWeight.SemiBold)
        Text(
            "Your crew of coding agents, in your pocket: answer permission requests, approve plans and sign-offs, and see every PR.",
            textAlign = TextAlign.Center,
            color = Muted,
        )
        Spacer(Modifier.height(8.dp))
        Text(
            "On your computer, open Orbyte › Settings › Phone, turn on the phone app and choose Pair a phone. Then scan the code.",
            textAlign = TextAlign.Center,
            style = MaterialTheme.typography.bodyMedium,
        )
        Button(
            onClick = {
                scan.launch(
                    ScanOptions()
                        .setDesiredBarcodeFormats(ScanOptions.QR_CODE)
                        .setPrompt("Scan the code in Orbyte › Settings › Phone")
                        .setBeepEnabled(false)
                        .setOrientationLocked(false)
                )
            },
            enabled = !busy,
            modifier = Modifier.fillMaxWidth().height(52.dp),
        ) {
            if (busy) CircularProgressIndicator(Modifier.size(20.dp), strokeWidth = 2.dp, color = MaterialTheme.colorScheme.onPrimary)
            else Text("Scan pairing code")
        }
        Text("or paste the link under the code", style = MaterialTheme.typography.bodySmall, color = Muted)
        OutlinedTextField(
            value = pasted,
            onValueChange = { pasted = it },
            modifier = Modifier.fillMaxWidth(),
            placeholder = { Text("http://100.64.0.5:7735/pair?code=…") },
            singleLine = true,
        )
        OutlinedButton(onClick = { pair(pasted) }, enabled = !busy && pasted.isNotBlank(), modifier = Modifier.fillMaxWidth()) {
            Text("Pair")
        }
        failure?.let { Text(it, color = Bad, textAlign = TextAlign.Center, style = MaterialTheme.typography.bodyMedium) }
        if (canCancel) TextButton(onClick = done) { Text("Cancel") }
    }
}
