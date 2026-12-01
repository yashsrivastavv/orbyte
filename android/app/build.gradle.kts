import java.util.Properties

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("org.jetbrains.kotlin.plugin.compose")
    id("org.jetbrains.kotlin.plugin.serialization")
}

// The release version comes from the tag (ORBYTE_VERSION=0.3.5); versionCode
// is derived from it so every release installs over the one before.
val orbyteVersion: String = (System.getenv("ORBYTE_VERSION") ?: "0.0.0").removePrefix("v")
val versionParts = orbyteVersion.split("-")[0].split(".").map { it.toIntOrNull() ?: 0 } + listOf(0, 0, 0)
val orbyteVersionCode = 1 + versionParts[0] * 1_000_000 + versionParts[1] * 1_000 + versionParts[2]

// Release signing: CI writes the keystore from the ANDROID_KEYSTORE secret.
// Without it, a release build is signed with the debug key (fine to try, but
// it cannot update an install signed with the real key).
val keystoreFile = System.getenv("ORBYTE_KEYSTORE_FILE")?.let { file(it) }
val signingProps = Properties().apply {
    System.getenv("ORBYTE_KEYSTORE_PASSWORD")?.let { setProperty("storePassword", it) }
    System.getenv("ORBYTE_KEY_ALIAS")?.let { setProperty("keyAlias", it) }
    System.getenv("ORBYTE_KEY_PASSWORD")?.let { setProperty("keyPassword", it) }
}

android {
    namespace = "dev.getorbyte.orbyte"
    compileSdk = 35

    defaultConfig {
        applicationId = "dev.getorbyte.orbyte"
        minSdk = 26
        targetSdk = 35
        versionCode = orbyteVersionCode
        versionName = orbyteVersion
    }

    signingConfigs {
        if (keystoreFile != null && keystoreFile.exists()) {
            create("release") {
                storeFile = keystoreFile
                storePassword = signingProps.getProperty("storePassword")
                keyAlias = signingProps.getProperty("keyAlias", "orbyte")
                keyPassword = signingProps.getProperty("keyPassword", signingProps.getProperty("storePassword"))
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
            signingConfig = signingConfigs.findByName("release") ?: signingConfigs.getByName("debug")
        }
        debug {
            applicationIdSuffix = ".debug"
            versionNameSuffix = "-debug"
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions {
        jvmTarget = "17"
    }
    buildFeatures {
        compose = true
        buildConfig = true
    }
    packaging {
        resources.excludes += "/META-INF/{AL2.0,LGPL2.1}"
    }
}

dependencies {
    val composeBom = platform("androidx.compose:compose-bom:2024.12.01")
    implementation(composeBom)
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.ui:ui-tooling-preview")
    debugImplementation("androidx.compose.ui:ui-tooling")

    implementation("androidx.core:core-ktx:1.15.0")
    implementation("androidx.activity:activity-compose:1.9.3")
    implementation("androidx.lifecycle:lifecycle-runtime-compose:2.8.7")
    implementation("androidx.lifecycle:lifecycle-process:2.8.7")
    implementation("androidx.work:work-runtime-ktx:2.10.0")
    implementation("org.jetbrains.kotlinx:kotlinx-serialization-json:1.7.3")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.9.0")
    implementation("com.squareup.okhttp3:okhttp:4.12.0")
    implementation("com.journeyapps:zxing-android-embedded:4.3.0")

    testImplementation("junit:junit:4.13.2")
}
